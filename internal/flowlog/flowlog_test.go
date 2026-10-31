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
