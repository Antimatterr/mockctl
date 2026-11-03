package flowlog

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
)

// Captured bodies are bounded by MaxBytes, not only by the flow count.
func TestBodyBudgetEvictsOldestFlows(t *testing.T) {
	l := New(events.NewBus())
	body := make([]byte, 1<<20)
	n := MaxBytes/len(body) + 10
	var last *Flow
	for i := 0; i < n; i++ {
		last = l.Begin(httptest.NewRequest("GET", "https://h/x", nil))
		l.Finish(last, func(f *Flow) { f.Response = &httpmsg.Snap{Body: body} })
	}
	if l.bytes > MaxBytes {
		t.Fatalf("log holds %d bytes, budget %d", l.bytes, MaxBytes)
	}
	if _, ok := l.Get(last.ID); !ok {
		t.Error("the newest flow was evicted")
	}
	if _, ok := l.Get("1"); ok {
		t.Error("the oldest flow should have been evicted")
	}
	// Updating an evicted flow must not corrupt the accounting.
	before := l.bytes
	first := &Flow{evicted: true}
	l.Update(first, func(f *Flow) { f.Response = &httpmsg.Snap{Body: body} })
	if l.bytes != before {
		t.Errorf("evicted flow changed the byte count: %d → %d", before, l.bytes)
	}
}

// In-between updates are coalesced; state changes are sent at once and never
// overtaken by an older coalesced update.
func TestUpdatesAreCoalesced(t *testing.T) {
	bus := events.NewBus()
	ch, cancel := bus.Subscribe(1000)
	defer cancel()
	l := New(bus)
	f := l.Begin(httptest.NewRequest("GET", "https://h/x", nil))
	for i := 0; i < 50; i++ {
		l.Update(f, func(f *Flow) { f.Status = 200 + i%2 })
	}
	l.Finish(f, nil)
	time.Sleep(2 * coalesceEvery)

	var got []Summary
	for len(ch) > 0 {
		got = append(got, (<-ch).Data.(Summary))
	}
	if len(got) > 3 {
		t.Errorf("%d events for one flow, want at most 3 (begin, coalesced, done)", len(got))
	}
	if last := got[len(got)-1]; last.State != "done" {
		t.Errorf("last event state = %q, want done (a coalesced update overtook it)", last.State)
	}
}

// Clear deletes finished flows and their bodies; a flow still in progress stays
// and can still finish.
func TestClearKeepsFlowsInProgress(t *testing.T) {
	bus := events.NewBus()
	ch, cancel := bus.Subscribe(100)
	defer cancel()
	l := New(bus)
	done := l.Begin(httptest.NewRequest("GET", "https://h/done", nil))
	l.Finish(done, func(f *Flow) { f.Response = &httpmsg.Snap{Body: make([]byte, 1000)} })
	active := l.Begin(httptest.NewRequest("GET", "https://h/slow", nil))

	if n := l.Clear(); n != 1 {
		t.Fatalf("Clear() = %d, want 1", n)
	}
	if _, ok := l.Get(done.ID); ok {
		t.Error("a finished flow survived Clear")
	}
	if l.bytes != 0 {
		t.Errorf("cleared bodies still counted: %d bytes", l.bytes)
	}
	if list, _ := l.List(0, 0); len(list) != 1 || list[0].ID != active.ID {
		t.Fatalf("after Clear: %+v, want only the flow in progress", list)
	}
	l.Finish(active, nil)
	if d, ok := l.Get(active.ID); !ok || d.State != "done" {
		t.Error("the flow in progress could not finish after Clear")
	}
	// Seq keeps counting, so "since" queries stay valid.
	if next := l.Begin(httptest.NewRequest("GET", "https://h/next", nil)); next.Seq != 3 {
		t.Errorf("seq after Clear = %d, want 3", next.Seq)
	}
	var cleared bool
	for len(ch) > 0 {
		if ev := <-ch; ev.Type == "cleared" {
			cleared = ev.Data.(map[string]int)["cleared"] == 1
		}
	}
	if !cleared {
		t.Error("no cleared event for dashboards")
	}
}

// Pinned flows survive Clear and a flood of new traffic; there is a limit.
func TestPinnedFlowsStay(t *testing.T) {
	bus := events.NewBus()
	ch, cancel := bus.Subscribe(10000)
	defer cancel()
	l := New(bus)
	keep := l.Begin(httptest.NewRequest("GET", "https://h/keep", nil))
	l.Finish(keep, nil)
	if s, found, err := l.Pin("1", true); err != nil || !found || !s.Pinned {
		t.Fatalf("Pin = %+v %v %v", s, found, err)
	}
	if _, found, _ := l.Pin("999", true); found {
		t.Error("pinned a flow that is not in the log")
	}
	var pinEvent bool
	for len(ch) > 0 {
		if ev := <-ch; ev.Type == "flow" && ev.Data.(Summary).Pinned {
			pinEvent = true
		}
	}
	if !pinEvent {
		t.Error("dashboards were not told about the pin")
	}

	for i := 0; i < Capacity+20; i++ { // enough new traffic to push out everything unpinned
		f := l.Begin(httptest.NewRequest("GET", "https://h/new", nil))
		l.Finish(f, nil)
	}
	if _, ok := l.Get(keep.ID); !ok {
		t.Fatal("new traffic pushed out a pinned flow")
	}
	if list, _ := l.List(0, 0); len(list) != Capacity+1 {
		t.Errorf("%d flows kept, want %d unpinned plus the pinned one", len(list), Capacity)
	}

	l.Clear()
	if list, _ := l.List(0, 0); len(list) != 1 || list[0].ID != keep.ID {
		t.Fatalf("after Clear: %+v, want only the pinned flow", list)
	}
	l.Pin(keep.ID, false)
	if l.Clear(); l.Pinned() != 0 {
		t.Error("pin count off after unpinning")
	}
	if list, _ := l.List(0, 0); len(list) != 0 {
		t.Error("an unpinned flow survived Clear")
	}

	// At most MaxPinned.
	for i := 0; i < MaxPinned+1; i++ {
		f := l.Begin(httptest.NewRequest("GET", "https://h/p", nil))
		l.Finish(f, nil)
		_, _, err := l.Pin(f.ID, true)
		if i < MaxPinned && err != nil {
			t.Fatalf("pin %d: %v", i, err)
		}
		if i == MaxPinned && err != ErrTooManyPins {
			t.Fatalf("pin %d: err = %v, want ErrTooManyPins", i, err)
		}
	}
}
