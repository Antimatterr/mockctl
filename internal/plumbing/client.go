package plumbing

import (
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ConnectionClient names the program on the other end of a local TCP
// connection, given the client's address as the server sees it, and the
// programs that started it: "mock (pid 4321) ← zsh (pid 4300) ← node (pid 4200)".
// path is the client program's file. Both are "" when the program can't be
// seen (it belongs to another user or the system) or the address isn't local.
func ConnectionClient(remoteAddr string, depth int) (chain, path string) {
	host, port, err := net.SplitHostPort(remoteAddr)
	if err != nil || !loopback(host) {
		return "", ""
	}
	pid := connectionOwner(port)
	if pid == 0 {
		return "", ""
	}
	var parts []string
	for i := 0; i < depth && pid > 1; i++ {
		ppid, comm, ok := processInfo(pid)
		if !ok {
			break
		}
		if i == 0 {
			path = comm
		}
		parts = append(parts, fmt.Sprintf("%s (pid %d)", strings.TrimPrefix(filepath.Base(comm), "-"), pid))
		pid = ppid
	}
	return strings.Join(parts, " ← "), path
}

// connectionOwner finds the process whose end of a TCP connection uses the
// local port: the client's socket reads "<ip>:<port>-><server>".
func connectionOwner(port string) int {
	out, _ := exec.Command("lsof", "-nP", "-iTCP:"+port, "-sTCP:ESTABLISHED", "-Fpn").Output()
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n"):
			local, _, ok := strings.Cut(line[1:], "->")
			if _, p, err := net.SplitHostPort(local); ok && err == nil && p == port {
				return pid
			}
		}
	}
	return 0
}

func processInfo(pid int) (ppid int, comm string, ok bool) {
	out, err := exec.Command("ps", "-o", "ppid=", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, "", false
	}
	f := strings.Fields(strings.TrimSpace(string(out)))
	if len(f) < 2 {
		return 0, "", false
	}
	ppid, _ = strconv.Atoi(f[0])
	return ppid, strings.Join(f[1:], " "), true
}
