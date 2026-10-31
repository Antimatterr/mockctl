// Package hold keeps paused (held) flows until someone edits and releases
// them through the control API.
//
// The proxy goroutine that serves a held flow blocks in Hold. Everything else
// (list, show, edit, resume, kill, wait) goes through the Registry.
package hold

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/httpmsg"
)

type Phase string

const (
	Request  Phase = "request"
	Response Phase = "response"
)

type Outcome string

const (
	Resumed    Outcome = "resumed"
	Killed     Outcome = "killed"
	Auto       Outcome = "auto"
	ClientGone Outcome = "client_gone"
)

var ErrNotFound = errors.New("no such held flow (already released?)")

// Info is the list view of a held flow (Held in docs/api.md).
type Info struct {
	ID       string    `json:"id"`
	FlowID   string    `json:"flow_id"`
	Phase    Phase     `json:"phase"`
	Rule     string    `json:"rule"`
	Since    time.Time `json:"since"`
	Deadline time.Time `json:"deadline"`
	Method   string    `json:"method"`
	URL      string    `json:"url"`
	Status   int       `json:"status"`
	Edited   bool      `json:"edited"`
}

type Detail struct {
	Info
	Message *httpmsg.Message `json:"message"`
	Request *httpmsg.Message `json:"request,omitempty"`
}

type held struct {
	info   Info
	msg    *httpmsg.Snap
	req    *httpmsg.Snap
	decide chan Outcome
}

type Registry struct {
	bus *events.Bus

	mu      sync.Mutex
	seq     int64
	items   map[string]*held
	arrived chan struct{} // closed and replaced whenever a flow is held
}

func New(bus *events.Bus) *Registry {
	return &Registry{bus: bus, items: map[string]*held{}, arrived: make(chan struct{})}
}

// Hold parks a flow until it is resumed, killed, or auto-released after
// timeout. It returns the final message (with any edits) and how it ended.
// req is the request, shown for context when a response is held.
func (r *Registry) Hold(ctx context.Context, flowID string, phase Phase, rule string, msg, req *httpmsg.Snap, timeout time.Duration) (*httpmsg.Snap, Outcome, bool) {
	now := time.Now()
	h := &held{msg: msg, req: req, decide: make(chan Outcome, 1)}
	h.info = Info{FlowID: flowID, Phase: phase, Rule: rule, Since: now, Deadline: now.Add(timeout)}
	h.refreshLine()

	r.mu.Lock()
	r.seq++
	h.info.ID = fmt.Sprintf("h-%06d", r.seq)
	r.items[h.info.ID] = h
	close(r.arrived)
	r.arrived = make(chan struct{})
	info := h.info
	r.mu.Unlock()
	r.bus.Publish("held", info)

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var out Outcome
	select {
	case out = <-h.decide:
	case <-timer.C:
		out = Auto
	case <-ctx.Done():
		out = ClientGone
	}

	r.mu.Lock()
	delete(r.items, h.info.ID)
	final, edited := h.msg, h.info.Edited
	r.mu.Unlock()
	r.bus.Publish("released", map[string]string{"id": info.ID, "flow_id": flowID, "how": string(out)})
	return final, out, edited
}

func (h *held) refreshLine() {
	h.info.Method, h.info.URL, h.info.Status = h.msg.Method, h.msg.URL, h.msg.Status
	if h.info.Phase == Response && h.req != nil {
		h.info.Method, h.info.URL = h.req.Method, h.req.URL
	}
}

func (h *held) detail() *Detail {
	d := &Detail{Info: h.info, Message: h.msg.Message()}
	if h.info.Phase == Response {
		d.Request = h.req.Message()
	}
	return d
}

func (r *Registry) List() []Info {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Info, 0, len(r.items))
	for _, h := range r.items {
		out = append(out, h.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.items)
}

func (r *Registry) Get(id string) (*Detail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.items[NormalizeID(id)]
	if h == nil {
		return nil, ErrNotFound
	}
	return h.detail(), nil
}

// Edit applies e to the held message. The edit is all-or-nothing.
func (r *Registry) Edit(id string, e *httpmsg.Edit) (*Detail, error) {
	r.mu.Lock()
	h := r.items[NormalizeID(id)]
	if h == nil {
		r.mu.Unlock()
		return nil, ErrNotFound
	}
	next := h.msg.Clone()
	if err := next.Apply(e, string(h.info.Phase)); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	h.msg = next
	h.info.Edited = true
	h.refreshLine()
	d, info := h.detail(), h.info
	r.mu.Unlock()
	r.bus.Publish("held", info)
	return d, nil
}

func (r *Registry) Resume(id string) error { return r.decide(id, Resumed) }

func (r *Registry) Kill(id string) error { return r.decide(id, Killed) }

func (r *Registry) decide(id string, out Outcome) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.items[NormalizeID(id)]
	if h == nil {
		return ErrNotFound
	}
	select {
	case h.decide <- out:
	default: // already decided; the proxy goroutine is releasing it
	}
	return nil
}

func (r *Registry) ResumeAll() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, h := range r.items {
		select {
		case h.decide <- Resumed:
			n++
		default:
		}
	}
	return n
}

// Wait returns the oldest held flow whose rule contains ruleFilter, waiting up
// to timeout for one to arrive. It returns nil on timeout.
func (r *Registry) Wait(ctx context.Context, timeout time.Duration, ruleFilter string) (*Detail, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		var best *held
		for _, h := range r.items {
			if strings.Contains(h.info.Rule, ruleFilter) && (best == nil || h.info.ID < best.info.ID) {
				best = h
			}
		}
		if best != nil {
			d := best.detail()
			r.mu.Unlock()
			return d, nil
		}
		arrived := r.arrived
		r.mu.Unlock()
		select {
		case <-arrived:
		case <-deadline.C:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// NormalizeID accepts "h-000007" or the short forms "7" and "000007".
func NormalizeID(id string) string {
	if n, err := strconv.Atoi(id); err == nil && n >= 0 {
		return fmt.Sprintf("h-%06d", n)
	}
	return id
}
