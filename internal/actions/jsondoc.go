package actions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Object is a JSON object that keeps its key order, so editing one field does
// not reshuffle the rest of a payload. Numbers are kept as json.Number so large
// IDs survive a round trip unchanged.
type Object struct {
	Keys []string
	Vals map[string]any
}

func (o *Object) set(k string, v any) {
	if _, ok := o.Vals[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.Vals[k] = v
}

func (o *Object) del(k string) {
	if _, ok := o.Vals[k]; !ok {
		return
	}
	delete(o.Vals, k)
	for i, key := range o.Keys {
		if key == k {
			o.Keys = append(o.Keys[:i:i], o.Keys[i+1:]...)
			break
		}
	}
}

// ParseJSON decodes data into *Object, []any, string, json.Number, bool or nil.
func ParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch d {
	case '{':
		obj := &Object{Vals: map[string]any{}}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			v, err := parseValue(dec)
			if err != nil {
				return nil, err
			}
			obj.set(kt.(string), v)
		}
		_, err := dec.Token()
		return obj, err
	case '[':
		arr := []any{}
		for dec.More() {
			v, err := parseValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token()
		return arr, err
	}
	return nil, fmt.Errorf("unexpected %v", d)
}

// MarshalJSON encodes a value produced by ParseJSON (or plain Go values from
// YAML) without escaping HTML characters.
func MarshalJSON(v any, indent bool) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeValue(&buf, v); err != nil {
		return nil, err
	}
	if !indent {
		return buf.Bytes(), nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, buf.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeValue(buf *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case *Object:
		return writeObject(buf, t.Keys, func(k string) any { return t.Vals[k] })
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return writeObject(buf, keys, func(k string) any { return t[k] })
	case []any:
		buf.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeValue(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		var tmp bytes.Buffer
		enc := json.NewEncoder(&tmp)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(t); err != nil {
			return err
		}
		buf.Write(bytes.TrimRight(tmp.Bytes(), "\n"))
		return nil
	}
}

func writeObject(buf *bytes.Buffer, keys []string, get func(string) any) error {
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeValue(buf, k); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := writeValue(buf, get(k)); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

type segKind int

const (
	segKey segKind = iota
	segIndex
	segAll
)

type seg struct {
	kind  segKind
	key   string
	index int
}

// parsePath accepts `a.b[0].c`, `items[*].id`, `["key.with.dots"]` and an
// optional leading `$`.
func parsePath(p string) ([]seg, error) {
	orig := p
	p = strings.TrimPrefix(p, "$")
	var segs []seg
	for i := 0; i < len(p); {
		switch p[i] {
		case '.':
			i++
			fallthrough
		default:
			j := i
			for j < len(p) && p[j] != '.' && p[j] != '[' {
				j++
			}
			if j == i {
				return nil, fmt.Errorf("path %q: empty key at position %d", orig, i)
			}
			segs = append(segs, seg{kind: segKey, key: p[i:j]})
			i = j
		case '[':
			j := strings.IndexByte(p[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("path %q: missing ]", orig)
			}
			inner := p[i+1 : i+j]
			i += j + 1
			switch {
			case inner == "*":
				segs = append(segs, seg{kind: segAll})
			case len(inner) >= 2 && (inner[0] == '"' || inner[0] == '\'') && inner[len(inner)-1] == inner[0]:
				segs = append(segs, seg{kind: segKey, key: inner[1 : len(inner)-1]})
			default:
				n, err := strconv.Atoi(inner)
				if err != nil {
					return nil, fmt.Errorf("path %q: bad index [%s]", orig, inner)
				}
				segs = append(segs, seg{kind: segIndex, index: n})
			}
		}
	}
	if len(segs) == 0 {
		return nil, fmt.Errorf("path %q is empty", orig)
	}
	return segs, nil
}

// SetPath sets the value at path, creating missing object keys on the way.
func SetPath(doc any, path string, val any) (any, error) {
	segs, err := parsePath(path)
	if err != nil {
		return doc, err
	}
	out, err := setIn(doc, segs, val)
	if err != nil {
		return doc, fmt.Errorf("json_set %s: %v", path, err)
	}
	return out, nil
}

func setIn(cur any, segs []seg, val any) (any, error) {
	if len(segs) == 0 {
		return val, nil
	}
	s, rest := segs[0], segs[1:]
	switch s.kind {
	case segKey:
		obj, ok := cur.(*Object)
		if cur == nil {
			obj, ok = &Object{Vals: map[string]any{}}, true
		}
		if !ok {
			return nil, fmt.Errorf("%q: parent is not an object", s.key)
		}
		nv, err := setIn(obj.Vals[s.key], rest, val)
		if err != nil {
			return nil, err
		}
		obj.set(s.key, nv)
		return obj, nil
	case segIndex:
		arr, ok := cur.([]any)
		if !ok {
			return nil, fmt.Errorf("[%d]: parent is not an array", s.index)
		}
		i := s.index
		if i < 0 {
			i += len(arr)
		}
		if i < 0 || i >= len(arr) {
			return nil, fmt.Errorf("[%d]: index out of range (length %d)", s.index, len(arr))
		}
		nv, err := setIn(arr[i], rest, val)
		if err != nil {
			return nil, err
		}
		arr[i] = nv
		return arr, nil
	default:
		switch c := cur.(type) {
		case []any:
			for i := range c {
				nv, err := setIn(c[i], rest, val)
				if err != nil {
					return nil, err
				}
				c[i] = nv
			}
			return c, nil
		case *Object:
			for _, k := range c.Keys {
				nv, err := setIn(c.Vals[k], rest, val)
				if err != nil {
					return nil, err
				}
				c.Vals[k] = nv
			}
			return c, nil
		}
		return nil, errors.New("[*]: parent is not an array or object")
	}
}

// RemovePath deletes the value at path. Missing keys are not an error.
func RemovePath(doc any, path string) (any, error) {
	segs, err := parsePath(path)
	if err != nil {
		return doc, err
	}
	out, err := removeIn(doc, segs)
	if err != nil {
		return doc, fmt.Errorf("json_remove %s: %v", path, err)
	}
	return out, nil
}

func removeIn(cur any, segs []seg) (any, error) {
	s, rest := segs[0], segs[1:]
	last := len(rest) == 0
	switch s.kind {
	case segKey:
		obj, ok := cur.(*Object)
		if !ok {
			return nil, fmt.Errorf("%q: parent is not an object", s.key)
		}
		if last {
			obj.del(s.key)
			return obj, nil
		}
		child, exists := obj.Vals[s.key]
		if !exists {
			return obj, nil
		}
		nv, err := removeIn(child, rest)
		if err != nil {
			return nil, err
		}
		obj.Vals[s.key] = nv
		return obj, nil
	case segIndex:
		arr, ok := cur.([]any)
		if !ok {
			return nil, fmt.Errorf("[%d]: parent is not an array", s.index)
		}
		i := s.index
		if i < 0 {
			i += len(arr)
		}
		if i < 0 || i >= len(arr) {
			return arr, nil
		}
		if last {
			return append(arr[:i:i], arr[i+1:]...), nil
		}
		nv, err := removeIn(arr[i], rest)
		if err != nil {
			return nil, err
		}
		arr[i] = nv
		return arr, nil
	default:
		switch c := cur.(type) {
		case []any:
			if last {
				return []any{}, nil
			}
			for i := range c {
				nv, err := removeIn(c[i], rest)
				if err != nil {
					return nil, err
				}
				c[i] = nv
			}
			return c, nil
		case *Object:
			if last {
				return &Object{Vals: map[string]any{}}, nil
			}
			for _, k := range c.Keys {
				nv, err := removeIn(c.Vals[k], rest)
				if err != nil {
					return nil, err
				}
				c.Vals[k] = nv
			}
			return c, nil
		}
		return nil, errors.New("[*]: parent is not an array or object")
	}
}

// PathValue is one json_set operation.
type PathValue struct {
	Path  string
	Value any
}

// ApplyJSON runs set and remove operations on a JSON body. The output keeps the
// input's layout style: indented if the input had line breaks, compact if not.
func ApplyJSON(body []byte, sets []PathValue, removes []string) ([]byte, error) {
	doc, err := ParseJSON(body)
	if err != nil {
		return body, fmt.Errorf("body is not valid JSON: %v", err)
	}
	for _, pv := range sets {
		if doc, err = SetPath(doc, pv.Path, pv.Value); err != nil {
			return body, err
		}
	}
	for _, p := range removes {
		if doc, err = RemovePath(doc, p); err != nil {
			return body, err
		}
	}
	return MarshalJSON(doc, bytes.Contains(body, []byte("\n")))
}

// ParseLooseValue interprets a CLI value: valid JSON is used as JSON (so
// `true`, `42` and `{"a":1}` keep their types), anything else is a string.
func ParseLooseValue(s string) any {
	if v, err := ParseJSON([]byte(s)); err == nil {
		return v
	}
	return s
}
