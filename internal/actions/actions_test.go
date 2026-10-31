package actions

import (
	"bytes"
	"compress/gzip"
	"errors"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

func TestApplyJSON(t *testing.T) {
	in := `{"z":1,"items":[{"id":12345678901234567890,"on":false},{"id":2}],"a":{"b":"<x>"}}`
	cases := []struct {
		name    string
		sets    []PathValue
		removes []string
		want    string
	}{
		{"set nested keeps order", []PathValue{{"a.b", "y"}}, nil,
			`{"z":1,"items":[{"id":12345678901234567890,"on":false},{"id":2}],"a":{"b":"y"}}`},
		{"wildcard", []PathValue{{"items[*].on", true}}, nil,
			`{"z":1,"items":[{"id":12345678901234567890,"on":true},{"id":2,"on":true}],"a":{"b":"<x>"}}`},
		{"create path", []PathValue{{"$.new.deep", map[string]any{"k": 1}}}, nil,
			`{"z":1,"items":[{"id":12345678901234567890,"on":false},{"id":2}],"a":{"b":"<x>"},"new":{"deep":{"k":1}}}`},
		{"negative index", []PathValue{{"items[-1].id", 3}}, nil,
			`{"z":1,"items":[{"id":12345678901234567890,"on":false},{"id":3}],"a":{"b":"<x>"}}`},
		{"remove key and element", nil, []string{"z", "items[0]", "missing.key"},
			`{"items":[{"id":2}],"a":{"b":"<x>"}}`},
		{"quoted key", []PathValue{{`["a"]["b"]`, nil}}, nil,
			`{"z":1,"items":[{"id":12345678901234567890,"on":false},{"id":2}],"a":{"b":null}}`},
	}
	for _, c := range cases {
		got, err := ApplyJSON([]byte(in), c.sets, c.removes)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.name, got, c.want)
		}
	}
	if _, err := ApplyJSON([]byte(in), []PathValue{{"items[9].x", 1}}, nil); err == nil {
		t.Error("out-of-range index should fail")
	}
	if _, err := ApplyJSON([]byte("not json"), []PathValue{{"a", 1}}, nil); err == nil {
		t.Error("non-JSON body should fail")
	}
	pretty, _ := ApplyJSON([]byte("{\n  \"a\": 1\n}"), []PathValue{{"a", 2}}, nil)
	if string(pretty) != "{\n  \"a\": 2\n}" {
		t.Errorf("indented input should stay indented: %q", pretty)
	}
}

func TestParseLooseValue(t *testing.T) {
	if v, _ := MarshalJSON(ParseLooseValue("true"), false); string(v) != "true" {
		t.Errorf("true -> %s", v)
	}
	if v, _ := MarshalJSON(ParseLooseValue("hello world"), false); string(v) != `"hello world"` {
		t.Errorf("string -> %s", v)
	}
	if v, _ := MarshalJSON(ParseLooseValue(`{"b":1,"a":2}`), false); string(v) != `{"b":1,"a":2}` {
		t.Errorf("object -> %s", v)
	}
}

func TestDecode(t *testing.T) {
	plain := []byte(`{"hello":"world"}`)
	var gz, br bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(plain)
	w.Close()
	bw := brotli.NewWriter(&br)
	bw.Write(plain)
	bw.Close()
	enc, _ := zstd.NewWriter(nil)
	zs := enc.EncodeAll(plain, nil)

	for name, c := range map[string]struct {
		data []byte
		enc  string
	}{
		"gzip": {gz.Bytes(), "gzip"}, "br": {br.Bytes(), "br"}, "zstd": {zs, "zstd"}, "identity": {plain, ""},
	} {
		got, err := Decode(c.data, c.enc, 1<<20)
		if err != nil || !bytes.Equal(got, plain) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	if _, err := Decode(plain, "compress", 1<<20); err == nil {
		t.Error("unknown encoding should fail")
	}
}

// A small compressed body must not be allowed to expand without limit.
func TestDecodeBombIsCapped(t *testing.T) {
	var bomb bytes.Buffer
	w := gzip.NewWriter(&bomb)
	w.Write(make([]byte, 50<<20)) // 50 MiB of zeros, ~50 KiB compressed
	w.Close()
	if _, err := Decode(bomb.Bytes(), "gzip", 1<<20); !errors.Is(err, ErrTooLarge) {
		t.Errorf("gzip bomb: err = %v, want ErrTooLarge", err)
	}
	enc, _ := zstd.NewWriter(nil)
	zbomb := enc.EncodeAll(make([]byte, 50<<20), nil)
	if _, err := Decode(zbomb, "zstd", 1<<20); err == nil {
		t.Error("zstd bomb was not stopped")
	}
	if _, err := Decode(bomb.Bytes(), "gzip, gzip, gzip", 1<<20); err == nil {
		t.Error("stacked encodings should be refused")
	}
}
