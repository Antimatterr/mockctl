// Package httpmsg holds snapshots of requests and responses: how they are
// shown to the CLI and dashboard, and how edits to held messages are applied.
package httpmsg

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/Antimatterr/mockctl/internal/actions"
)

// MaxLogBody is how much of each body the traffic log keeps.
const MaxLogBody = 1 << 20

// Snap is a captured request or response.
type Snap struct {
	Method string
	URL    string
	Status int
	Header http.Header
	Body   []byte
	// Size is the full body size; it exceeds len(Body) when Truncated.
	Size      int64
	Truncated bool
	// Encoding is set when Body is still content-encoded because it could
	// not be decoded (for example, it was truncated).
	Encoding string
}

func RequestSnap(req *http.Request, body []byte) *Snap {
	return &Snap{Method: req.Method, URL: req.URL.String(), Header: req.Header.Clone(), Body: body, Size: int64(len(body))}
}

func ResponseSnap(resp *http.Response, body []byte) *Snap {
	return &Snap{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: body, Size: int64(len(body))}
}

// Capped returns a copy whose body is cut to MaxLogBody, for the traffic log.
func (s *Snap) Capped() *Snap {
	if s == nil || len(s.Body) <= MaxLogBody {
		return s
	}
	c := *s
	c.Body = s.Body[:MaxLogBody]
	c.Truncated = true
	return &c
}

func (s *Snap) Clone() *Snap {
	if s == nil {
		return nil
	}
	c := *s
	c.Header = s.Header.Clone()
	c.Body = bytes.Clone(s.Body)
	return &c
}

// Message is the JSON view of a Snap.
type Message struct {
	Method      string              `json:"method,omitempty"`
	URL         string              `json:"url,omitempty"`
	Status      int                 `json:"status,omitempty"`
	Headers     map[string][]string `json:"headers"`
	Body        string              `json:"body"`
	BodyBase64  string              `json:"body_base64,omitempty"`
	BodySize    int64               `json:"body_size"`
	Truncated   bool                `json:"truncated"`
	ContentType string              `json:"content_type"`
	Encoding    string              `json:"encoding,omitempty"`
}

func (s *Snap) Message() *Message {
	if s == nil {
		return nil
	}
	m := &Message{
		Method: s.Method, URL: s.URL, Status: s.Status,
		Headers: map[string][]string{}, BodySize: s.Size, Truncated: s.Truncated,
		ContentType: s.Header.Get("Content-Type"), Encoding: s.Encoding,
	}
	for k, v := range s.Header {
		m.Headers[k] = v
	}
	switch {
	case s.Encoding != "" || !utf8.Valid(s.Body):
		m.BodyBase64 = base64.StdEncoding.EncodeToString(s.Body)
	case !s.Truncated && looksJSON(m.ContentType, s.Body):
		var out bytes.Buffer
		if json.Indent(&out, s.Body, "", "  ") == nil {
			m.Body = out.String()
		} else {
			m.Body = string(s.Body)
		}
	default:
		m.Body = string(s.Body)
	}
	return m
}

func looksJSON(contentType string, body []byte) bool {
	if strings.Contains(contentType, "json") {
		return true
	}
	t := bytes.TrimSpace(body)
	return len(t) > 0 && (t[0] == '{' || t[0] == '[')
}

// Edit changes a held message. See docs/api.md for field semantics.
type Edit struct {
	Method        string            `json:"method,omitempty"`
	URL           string            `json:"url,omitempty"`
	Status        int               `json:"status,omitempty"`
	SetHeaders    map[string]string `json:"set_headers,omitempty"`
	RemoveHeaders []string          `json:"remove_headers,omitempty"`
	Body          *string           `json:"body,omitempty"`
	BodyBase64    *string           `json:"body_base64,omitempty"`
	JSONSet       []JSONSetOp       `json:"json_set,omitempty"`
	JSONRemove    []string          `json:"json_remove,omitempty"`
}

// JSONSetOp is encoded as a two-element array: ["path", value].
type JSONSetOp struct {
	Path  string
	Value json.RawMessage
}

func (o *JSONSetOp) UnmarshalJSON(b []byte) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil || len(pair) != 2 {
		return errors.New(`json_set entries must be ["path", value]`)
	}
	if err := json.Unmarshal(pair[0], &o.Path); err != nil {
		return errors.New("json_set path must be a string")
	}
	o.Value = pair[1]
	return nil
}

func (o JSONSetOp) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{o.Path, o.Value})
}

// Apply edits the snapshot in place. phase is "request" or "response".
func (s *Snap) Apply(e *Edit, phase string) error {
	if phase == "request" {
		if e.Status != 0 {
			return errors.New("status can only be edited on a held response")
		}
		if e.Method != "" {
			s.Method = strings.ToUpper(e.Method)
		}
		if e.URL != "" {
			u, err := url.Parse(e.URL)
			if err != nil || !u.IsAbs() {
				return fmt.Errorf("url %q must be absolute", e.URL)
			}
			s.URL = u.String()
		}
	} else {
		if e.Method != "" || e.URL != "" {
			return errors.New("method and url can only be edited on a held request")
		}
		if e.Status != 0 {
			if e.Status < 100 || e.Status > 999 {
				return fmt.Errorf("invalid status %d", e.Status)
			}
			s.Status = e.Status
		}
	}
	for _, k := range e.RemoveHeaders {
		s.Header.Del(k)
	}
	for k, v := range e.SetHeaders {
		s.Header.Set(k, v)
	}
	switch {
	case e.Body != nil:
		s.Body = []byte(*e.Body)
	case e.BodyBase64 != nil:
		b, err := base64.StdEncoding.DecodeString(*e.BodyBase64)
		if err != nil {
			return fmt.Errorf("body_base64: %v", err)
		}
		s.Body = b
	}
	if len(e.JSONSet) > 0 || len(e.JSONRemove) > 0 {
		sets := make([]actions.PathValue, len(e.JSONSet))
		for i, op := range e.JSONSet {
			v, err := actions.ParseJSON(op.Value)
			if err != nil {
				return fmt.Errorf("json_set %s: value is not JSON: %v", op.Path, err)
			}
			sets[i] = actions.PathValue{Path: op.Path, Value: v}
		}
		out, err := actions.ApplyJSON(s.Body, sets, e.JSONRemove)
		if err != nil {
			return err
		}
		s.Body = out
	}
	s.Size = int64(len(s.Body))
	return nil
}
