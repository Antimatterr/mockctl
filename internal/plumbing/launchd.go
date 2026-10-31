//go:build darwin

package plumbing

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// ErrNotLaunchd means the process has no socket of that name from launchd:
// it was started by hand, or by an agent installed before launchd held the ports.
var ErrNotLaunchd = errors.New("no socket from launchd")

var launch struct {
	once     sync.Once
	err      error
	activate func(name, fds, count unsafe.Pointer) int32 // launch_activate_socket(3)
	free     func(p unsafe.Pointer)
}

// libSystem is called without cgo (release builds have none) through purego.
func loadLaunch() {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		launch.err = fmt.Errorf("loading libSystem: %v", err)
		return
	}
	purego.RegisterLibFunc(&launch.activate, lib, "launch_activate_socket")
	purego.RegisterLibFunc(&launch.free, lib, "free")
}

// LaunchdListener returns the listening socket that launchd holds for this
// job under name (a key of the agent's Sockets). launchd keeps the port for
// as long as the agent is loaded, so it stays taken while mock restarts.
func LaunchdListener(name string) (net.Listener, error) {
	launch.once.Do(loadLaunch)
	if launch.err != nil {
		return nil, launch.err
	}
	cname := append([]byte(name), 0)
	var fds *int32
	var count uintptr
	if rc := syscall.Errno(launch.activate(unsafe.Pointer(&cname[0]), unsafe.Pointer(&fds), unsafe.Pointer(&count))); rc != 0 {
		if rc == syscall.ESRCH || rc == syscall.ENOENT { // not a launchd job, or no such socket
			return nil, ErrNotLaunchd
		}
		return nil, fmt.Errorf("socket %q from launchd: %v", name, rc)
	}
	defer launch.free(unsafe.Pointer(fds))
	list := unsafe.Slice(fds, count)
	if len(list) != 1 {
		for _, fd := range list {
			syscall.Close(int(fd))
		}
		return nil, fmt.Errorf("socket %q from launchd: got %d sockets, want 1", name, len(list))
	}
	f := os.NewFile(uintptr(list[0]), "launchd:"+name)
	defer f.Close() // FileListener works on a duplicate
	return net.FileListener(f)
}
