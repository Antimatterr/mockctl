//go:build darwin

package plumbing

import (
	"errors"
	"testing"
)

// `go test` is not a launchd job: the call must work and say so, which also
// proves the libSystem binding (no cgo) is right.
func TestLaunchdListenerOutsideLaunchd(t *testing.T) {
	for _, name := range []string{"proxy", "control"} {
		if l, err := LaunchdListener(name); !errors.Is(err, ErrNotLaunchd) {
			t.Fatalf("LaunchdListener(%q) = %v, %v; want ErrNotLaunchd", name, l, err)
		}
	}
}
