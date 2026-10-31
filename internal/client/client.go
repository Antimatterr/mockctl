// Package client is the `mock` CLI's connection to the control API.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Client struct {
	Base  string
	Token string
	http  *http.Client
}

// ErrNoContent is returned for 204 responses (e.g. `wait` timing out).
var ErrNoContent = errors.New("no content")

// ErrRemote is returned by New for an API address that is not this machine.
var ErrRemote = errors.New("it is not this Mac")

// New connects to the control API at base. Every request carries the API
// token, so base must be this machine unless allowRemote: an address planted
// in MOCKCTL_API (say by a cloned project's .env file) must not get it.
func New(root, base string, allowRemote bool) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("API address %q: want http://host:port", base)
	}
	if !allowRemote && !IsLoopback(u.Hostname()) {
		return nil, ErrRemote
	}
	path := filepath.Join(root, "state", "token")
	tok, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		// mock serve writes a new token each time it starts and deletes it when it stops.
		return nil, fmt.Errorf("mock serve isn't running: there is no API token in %s", filepath.Dir(path))
	}
	if err != nil {
		return nil, fmt.Errorf("reading the API token: %v", err)
	}
	// Redirects are never followed: Go would forward X-Mock-Token to the new
	// host, so whatever answers on base could send the token anywhere.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{Base: strings.TrimRight(base, "/"), Token: strings.TrimSpace(string(tok)), http: hc}, nil
}

// IsLoopback reports whether host (without a port) names this machine.
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Do sends a JSON request and decodes the JSON response into out (if non-nil).
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Mock-Token", c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach mock serve at %s (is it running? try `mock status` or `mock setup agent`): %v", c.Base, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return ErrNoContent
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out == nil {
		return nil
	}
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = data
		return nil
	}
	return json.Unmarshal(data, out)
}

func (c *Client) Get(path string, out any) error {
	return c.Do(context.Background(), http.MethodGet, path, nil, out)
}

func (c *Client) Post(path string, in, out any) error {
	if in == nil {
		in = struct{}{}
	}
	return c.Do(context.Background(), http.MethodPost, path, in, out)
}

// Event is one server-sent event.
type Event struct {
	Type string
	Data json.RawMessage
}

// Stream calls fn for every event until ctx ends or the stream breaks.
func (c *Client) Stream(ctx context.Context, fn func(Event)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Mock-Token", c.Token)
	resp, err := c.http.Do(req) // no timeout: the stream stays open
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("event stream: %s", resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var ev Event
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			ev.Type = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			ev.Data = json.RawMessage(strings.TrimPrefix(line, "data: "))
		case line == "" && ev.Type != "":
			fn(ev)
			ev = Event{}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("event stream closed")
}
