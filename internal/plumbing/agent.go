package plumbing

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"
)

// AgentLabel names the LaunchAgent that keeps `mock serve` running.
const AgentLabel = "com.mockctl.serve"

func plistPath(label string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

func AgentPlistPath() string { return plistPath(AgentLabel) }

func target(label string) string { return fmt.Sprintf("gui/%d/%s", os.Getuid(), label) }

func agentTarget() string { return target(AgentLabel) }

var plistTmpl = template.Must(template.New("plist").Funcs(template.FuncMap{"x": xmlText}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{{x .Label}}</string>
  <key>ProgramArguments</key>
  <array>
{{- range .Args}}
    <string>{{x .}}</string>
{{- end}}
  </array>
{{- if .Sockets}}
  <key>Sockets</key>
  <dict>
{{- range .Sockets}}
    <key>{{x .Name}}</key>
    <dict>
      <key>SockNodeName</key>
      <string>{{x .Host}}</string>
      <key>SockServiceName</key>
      <string>{{x .Port}}</string>
    </dict>
{{- end}}
  </dict>
{{- end}}
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>Umask</key>
  <integer>63</integer>
  <key>StandardOutPath</key>
  <string>{{x .Log}}</string>
  <key>StandardErrorPath</key>
  <string>{{x .Log}}</string>
</dict>
</plist>
`))

func xmlText(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// AgentSocket is a port that launchd opens when the agent loads and holds
// until it is unloaded, handing it to `mock serve` at every start. If mock
// crashes, the port stays taken, so no other program can grab it and receive
// the traffic macOS sends there.
type AgentSocket struct{ Name, Host, Port string }

func renderPlist(args []string, logFile string, sockets []AgentSocket) ([]byte, error) {
	var buf bytes.Buffer
	err := plistTmpl.Execute(&buf, map[string]any{"Label": AgentLabel, "Args": args, "Log": logFile, "Sockets": sockets})
	return buf.Bytes(), err
}

// InstallAgent writes the LaunchAgent plist and (re)loads it, so `mock serve`
// starts now and at every login. extraArgs are appended to `serve`.
func InstallAgent(binary, root string, extraArgs []string, sockets []AgentSocket) (string, error) {
	logFile := filepath.Join(root, "state", "logs", "serve.log")
	if err := os.MkdirAll(filepath.Dir(logFile), 0o700); err != nil {
		return "", err
	}
	plist, err := renderPlist(append([]string{binary, "serve", "--root", root}, extraArgs...), logFile, sockets)
	if err != nil {
		return "", err
	}
	path := AgentPlistPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, plist, 0o644); err != nil {
		return "", err
	}
	return path, loadAgent(path)
}

// loadAgent (re)loads the agent from its plist. bootout returns before
// launchd has finished removing the old job, and loading it again meanwhile
// fails with "Bootstrap failed: 5: Input/output error", leaving mock stopped.
// So it waits for the old job to go, and retries.
func loadAgent(path string) error {
	exec.Command("launchctl", "bootout", agentTarget()).Run() // not loaded yet is fine
	for i := 0; i < 50 && AgentLoaded(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	var out []byte
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if out, err = exec.Command("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), path).CombinedOutput(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
}

func UninstallAgent() error {
	exec.Command("launchctl", "bootout", agentTarget()).Run()
	if err := os.Remove(AgentPlistPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RestartAgent restarts `mock serve`, e.g. after installing a new binary.
func RestartAgent() error {
	if out, err := exec.Command("launchctl", "kickstart", "-k", agentTarget()).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl kickstart: %v: %s (is the agent installed? `mock setup agent`)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func AgentLoaded() bool { return exec.Command("launchctl", "print", agentTarget()).Run() == nil }

// AgentHoldsPorts reports whether the loaded agent has launchd hold mock's
// ports (agents installed before that listen themselves).
func AgentHoldsPorts() bool {
	data, err := os.ReadFile(AgentPlistPath())
	return err == nil && bytes.Contains(data, []byte("<key>Sockets</key>")) && AgentLoaded()
}

// PortHolder names the program listening on a local TCP port, such as
// "node (pid 4321)". It returns "" when nothing listens there, or when the
// listener belongs to another user or the system, which lsof can't show.
func PortHolder(port int) string {
	out, _ := exec.Command("lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc").Output()
	var pid, cmd string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") && pid == "" {
			pid = line[1:]
		} else if strings.HasPrefix(line, "c") && cmd == "" {
			cmd = line[1:]
		}
	}
	if pid == "" {
		return ""
	}
	return fmt.Sprintf("%s (pid %s)", cmd, pid)
}
