// Package flowlog keeps the recent traffic of intercepted hosts in a ring
// buffer and publishes every change to the event bus.
package flowlog

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Antimatterr/mockctl/internal/actions"
	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
)

// The log keeps at most Capacity flows and MaxBytes of captured bodies;
// the oldest flows go first.
const (
	Capacity = 500
	MaxBytes = 64 << 20
)

// Summary is the list view of a flow (see FlowSummary in docs/api.md).
type Summary struct {
	ID         string    `json:"id"`
	Seq        int64     `json:"seq"`
	Start      time.Time `json:"start"`
	DurationMS int64     `json:"duration_ms"`
	Method     string    `json:"method"`
	URL        string    `json:"url"`
	Host       string    `json:"host"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	Actions    []string  `json:"actions"`
	Rules      []string  `json:"rules"`
	Error      string    `json:"error"`
	State      string    `json:"state"`
	// ContentType is the response Content-Type ("" until there is one).
	ContentType string `json:"content_type"`
	// Pinned flows stay through Clear and are never pushed out by new traffic.
	Pinned bool `json:"pinned,omitempty"`
}

type Detail struct {
	Summary
	Request          *httpmsg.Message `json:"request"`
	Response         *httpmsg.Message `json:"response"`
	OriginalRequest  *httpmsg.Message `json:"original_request"`
	OriginalResponse *httpmsg.Message `json:"original_response"`
}

// Flow is one request/response pair. Its fields are guarded by the Log's
// mutex: change them only inside Log.Update or Log.Finish.
type Flow struct {
	Summary
	Request, Response, OrigRequest, OrigResponse *httpmsg.Snap

	bodyBytes int64 // counted against MaxBytes while the flow is in the log
	evicted   bool
}

func (f *Flow) bodySize() int64 {
	var n int64
	for _, s := range []*httpmsg.Snap{f.Request, f.Response, f.OrigRequest, f.OrigResponse} {
		if s != nil {
			n += int64(len(s.Body))
		}
	}
	return n
}

// AddAction records an action once, keeping the order actions happened in.
func (f *Flow) AddAction(a string) {
	if !slices.Contains(f.Actions, a) {
		f.Actions = append(f.Actions, a)
	}
}

func (f *Flow) AddError(msg string) {
	if f.Error != "" {
		f.Error += "; "
	}
	f.Error += msg
}

type Log struct {
	bus *events.Bus

	mu     sync.Mutex
	seq    int64
	ring   []*Flow
	byID   map[string]*Flow
	total  int64
	bytes  int64 // body bytes held by the flows in ring
	pinned int   // flows in ring that are pinned

	// Updates between state changes are coalesced: the latest summary per
	// flow waits here and is published at most every coalesceEvery.
	pending   map[string]Summary
	scheduled bool
}

// coalesceEvery bounds how often in-between updates of one flow are sent to
// dashboards; state changes (held, released, done) are always sent at once.
const coalesceEvery = 100 * time.Millisecond

func New(bus *events.Bus) *Log {
	return &Log{bus: bus, byID: map[string]*Flow{}, pending: map[string]Summary{}}
}

func (l *Log) Begin(req *http.Request) *Flow {
	l.mu.Lock()
	l.seq++
	l.total++
	f := &Flow{Summary: Summary{
		ID: fmt.Sprintf("f-%06d", l.seq), Seq: l.seq, Start: time.Now(),
		Method: req.Method, URL: req.URL.String(), Host: req.URL.Hostname(), Path: req.URL.Path,
		Actions: []string{}, Rules: []string{}, State: "active",
	}}
	if len(l.ring) >= Capacity+l.pinned {
		l.evictOldest()
	}
	l.ring = append(l.ring, f)
	l.byID[f.ID] = f
	l.bus.Publish("flow", f.copySummary())
	l.mu.Unlock()
	return f
}

// Update changes a flow and notifies dashboards. Publishing happens under the
// lock so a coalesced older summary can never overtake a newer one.
func (l *Log) Update(f *Flow, fn func(f *Flow)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	before := f.State
	fn(f)
	if !f.evicted {
		n := f.bodySize()
		l.bytes += n - f.bodyBytes
		f.bodyBytes = n
		for l.bytes > MaxBytes && len(l.ring) > 1 && l.evictOldest() {
		}
	}
	if f.State != before {
		delete(l.pending, f.ID)
		l.bus.Publish("flow", f.copySummary())
		return
	}
	l.pending[f.ID] = f.copySummary()
	if !l.scheduled {
		l.scheduled = true
		time.AfterFunc(coalesceEvery, l.flush)
	}
}

func (l *Log) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch := make([]Summary, 0, len(l.pending))
	for _, s := range l.pending {
		batch = append(batch, s)
	}
	clear(l.pending)
	l.scheduled = false
	slices.SortFunc(batch, func(a, b Summary) int { return int(a.Seq - b.Seq) })
	for _, s := range batch {
		l.bus.Publish("flow", s)
	}
}

// evictOldest drops the oldest flow that is not pinned; false if every flow is.
func (l *Log) evictOldest() bool {
	i := slices.IndexFunc(l.ring, func(f *Flow) bool { return !f.Pinned })
	if i < 0 {
		return false
	}
	old := l.ring[i]
	l.ring = slices.Delete(l.ring, i, i+1)
	delete(l.byID, old.ID)
	l.bytes -= old.bodyBytes
	old.evicted = true
	return true
}

// MaxPinned bounds the pinned flows, which are never evicted.
const MaxPinned = 50

// ErrTooManyPins is returned when MaxPinned flows are pinned already.
var ErrTooManyPins = fmt.Errorf("%d requests are pinned already, the most mock keeps: unpin some first", MaxPinned)

// Pin pins or unpins a flow and returns its summary; found is false if the
// flow is not in the log.
func (l *Log) Pin(id string, on bool) (s Summary, found bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.byID[NormalizeID(id)]
	if f == nil {
		return Summary{}, false, nil
	}
	if f.Pinned != on {
		if on && l.pinned >= MaxPinned {
			return f.copySummary(), true, ErrTooManyPins
		}
		f.Pinned = on
		if on {
			l.pinned++
		} else {
			l.pinned--
		}
		l.bus.Publish("flow", f.copySummary())
	}
	return f.copySummary(), true, nil
}

// Pinned counts the pinned flows.
func (l *Log) Pinned() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pinned
}

// Clear deletes every finished flow, bodies included, and returns how many.
// Pinned flows stay, and so do flows still in progress or held: they are about
// to finish, and their updates need a flow to land on. Dashboards are told
// with a "cleared" event.
func (l *Log) Clear() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	keep := make([]*Flow, 0, len(l.ring))
	n := 0
	for _, f := range l.ring {
		if f.State != "done" || f.Pinned {
			keep = append(keep, f)
			continue
		}
		delete(l.byID, f.ID)
		delete(l.pending, f.ID)
		l.bytes -= f.bodyBytes
		f.evicted = true
		n++
	}
	l.ring = keep
	l.bus.Publish("cleared", map[string]int{"cleared": n, "kept": len(keep)})
	return n
}

// Finish marks the flow done. A flow with no recorded action is a PASS.
func (l *Log) Finish(f *Flow, fn func(f *Flow)) {
	l.Update(f, func(f *Flow) {
		if fn != nil {
			fn(f)
		}
		if len(f.Actions) == 0 {
			f.Actions = append(f.Actions, "PASS")
		}
		f.State = "done"
		f.DurationMS = time.Since(f.Start).Milliseconds()
	})
}

func (f *Flow) copySummary() Summary {
	s := f.Summary
	s.Actions = slices.Clone(f.Actions)
	s.Rules = slices.Clone(f.Rules)
	return s
}

// List returns flows with seq > since, oldest first, at most limit of the newest.
func (l *Log) List(since int64, limit int) ([]Summary, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Summary{}
	for _, f := range l.ring {
		if f.Seq > since {
			out = append(out, f.copySummary())
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, l.seq
}

func (l *Log) Total() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
}

func (l *Log) Get(id string) (*Detail, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.byID[NormalizeID(id)]
	if f == nil {
		return nil, false
	}
	return &Detail{
		Summary: f.copySummary(), Request: f.Request.Message(), Response: f.Response.Message(),
		OriginalRequest: f.OrigRequest.Message(), OriginalResponse: f.OrigResponse.Message(),
	}, true
}

// NormalizeID accepts "f-000042" or the short forms "42" and "000042".
func NormalizeID(id string) string { return normalize("f-", id) }

func normalize(prefix, id string) string {
	if n, err := strconv.Atoi(id); err == nil && n >= 0 {
		return fmt.Sprintf("%s%06d", prefix, n)
	}
	return id
}

// Tee wraps a response body so the first `limit` bytes are copied while the
// client reads it; done runs once with the decoded snapshot when the body
// finishes. Streaming responses keep streaming.
func Tee(resp *http.Response, limit int, done func(*httpmsg.Snap, error)) {
	t := &teeBody{rc: resp.Body, limit: limit, header: resp.Header.Clone(), status: resp.StatusCode, done: done}
	resp.Body = t
}

type teeBody struct {
	rc     io.ReadCloser
	limit  int
	header http.Header
	status int
	buf    bytes.Buffer
	total  int64
	once   sync.Once
	done   func(*httpmsg.Snap, error)
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.rc.Read(p)
	if n > 0 {
		t.total += int64(n)
		if room := t.limit - t.buf.Len(); room > 0 {
			t.buf.Write(p[:min(n, room)])
		}
	}
	if err != nil {
		t.finish(err)
	}
	return n, err
}

func (t *teeBody) Close() error {
	err := t.rc.Close()
	t.finish(nil)
	return err
}

func (t *teeBody) finish(err error) {
	t.once.Do(func() {
		if err == io.EOF {
			err = nil
		}
		raw := t.buf.Bytes()
		snap := &httpmsg.Snap{Status: t.status, Header: t.header, Body: raw, Size: t.total, Truncated: t.total > int64(len(raw))}
		if enc := t.header.Get("Content-Encoding"); enc != "" {
			// A truncated body cannot be decoded; keep it encoded rather than try.
			snap.Encoding = enc
			if !snap.Truncated {
				if dec, derr := actions.Decode(raw, enc, int64(t.limit)); derr == nil {
					snap.Body, snap.Size, snap.Encoding = dec, int64(len(dec)), ""
				}
			}
		}
		t.done(snap, err)
	})
}
