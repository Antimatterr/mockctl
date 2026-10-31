package actions

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// maxEncodings bounds stacked encodings such as "gzip, gzip, gzip", which
// only show up in decompression bombs.
const maxEncodings = 2

var ErrTooLarge = errors.New("decoded body is too large")

// Decode removes a Content-Encoding (possibly a comma-separated list applied
// in order) from body. The decoded size is capped at max bytes, so a small
// compressed body cannot expand into gigabytes.
func Decode(body []byte, contentEncoding string, max int64) ([]byte, error) {
	encs := strings.Split(contentEncoding, ",")
	if len(encs) > maxEncodings {
		return nil, fmt.Errorf("%d stacked content encodings (at most %d)", len(encs), maxEncodings)
	}
	slices.Reverse(encs)
	for _, enc := range encs {
		var r io.Reader
		in := bytes.NewReader(body)
		switch strings.ToLower(strings.TrimSpace(enc)) {
		case "", "identity":
			continue
		case "gzip", "x-gzip":
			zr, err := gzip.NewReader(in)
			if err != nil {
				return nil, fmt.Errorf("decoding gzip: %v", err)
			}
			r = zr
		case "deflate":
			// "deflate" is zlib-wrapped per the RFC, but some servers send raw deflate.
			if zr, err := zlib.NewReader(in); err == nil {
				r = zr
			} else {
				r = flate.NewReader(bytes.NewReader(body))
			}
		case "br":
			r = brotli.NewReader(in)
		case "zstd":
			d, err := zstd.NewReader(in, zstd.WithDecoderMaxMemory(uint64(max)), zstd.WithDecoderConcurrency(1))
			if err != nil {
				return nil, fmt.Errorf("decoding zstd: %v", err)
			}
			defer d.Close()
			r = d
		default:
			return nil, fmt.Errorf("unsupported Content-Encoding %q", enc)
		}
		out, err := io.ReadAll(io.LimitReader(r, max+1))
		if err != nil {
			return nil, fmt.Errorf("decoding %s: %v", strings.TrimSpace(enc), err)
		}
		if int64(len(out)) > max {
			return nil, fmt.Errorf("%w (over %d bytes after %s)", ErrTooLarge, max, strings.TrimSpace(enc))
		}
		body = out
	}
	return body, nil
}
