//go:build !darwin

package plumbing

import (
	"errors"
	"net"
)

// ErrNotLaunchd means the process has no socket of that name from launchd.
var ErrNotLaunchd = errors.New("no socket from launchd")

// LaunchdListener exists only on macOS.
func LaunchdListener(string) (net.Listener, error) { return nil, ErrNotLaunchd }
