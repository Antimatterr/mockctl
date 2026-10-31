// Package actions implements what mocks do to traffic (canned responses,
// request changes) plus JSON path edits and body decoding for held flows.
package actions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Antimatterr/mockctl/internal/rules"
)

// BuildResponse makes the canned response of a response mock. Without a
// Content-Type header, one is guessed from the body.
func BuildResponse(req *http.Request, rs *rules.Respond) *http.Response {
	body := []byte(rs.Body)
	h := http.Header{}
	for k, v := range rs.Headers {
		h.Set(k, v)
	}
	if h.Get("Content-Type") == "" && len(body) > 0 {
		h.Set("Content-Type", ContentTypeFor(body))
	}
	status := rs.Status
	if status == 0 {
		status = http.StatusOK
	}
	return NewResponse(req, status, h, body)
}

func NewResponse(req *http.Request, status int, h http.Header, body []byte) *http.Response {
	resp := &http.Response{
		StatusCode: status,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     h,
		Request:    req,
	}
	SetStatus(resp, status)
	SetResponseBody(resp, body)
	return resp
}

func SetStatus(resp *http.Response, status int) {
	resp.StatusCode = status
	resp.Status = fmt.Sprintf("%d %s", status, http.StatusText(status))
}

// SetResponseBody replaces the body with already-decoded bytes.
func SetResponseBody(resp *http.Response, body []byte) {
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Del("Content-Encoding")
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
}

func SetRequestBody(req *http.Request, body []byte) {
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	if len(body) == 0 && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
		req.Header.Del("Content-Length")
		req.Body = http.NoBody
		return
	}
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))
}

// SetRequestURL points the request at a new absolute URL (map remote).
func SetRequestURL(req *http.Request, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if !u.IsAbs() || u.Host == "" {
		return fmt.Errorf("url %q must be absolute, e.g. https://host/path", raw)
	}
	req.URL = u
	req.Host = u.Host
	return nil
}

// ContentTypeFor guesses the type of a pasted body: JSON is detected, the
// rest is sniffed.
func ContentTypeFor(body []byte) string {
	if t := bytes.TrimSpace(body); len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
		return "application/json; charset=utf-8"
	}
	return http.DetectContentType(body)
}
