package plumbing

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func CharlesConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Preferences", "com.xk72.Charles.config")
}

// CharlesState is the part of Charles's config that matters to mockctl.
type CharlesState struct {
	ProxyPort       int
	ExternalEnabled bool
	HTTP, HTTPS     ExternalProxy
	SSLHosts        []string
}

type ExternalProxy struct {
	Active bool
	Host   string
	Port   int
}

func ReadCharles(path string) (*CharlesState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Proxy struct {
			Port int `xml:"port"`
			SSL  []struct {
				Host    string `xml:"location>host"`
				Enabled bool   `xml:"enabled"`
			} `xml:"sslLocations>locationPatterns>locationMatch"`
		} `xml:"proxyConfiguration"`
		External struct {
			Entries []struct {
				Kind string        `xml:"string"`
				Conf ExternalProxy `xml:"mutableExternalProxyConfiguration"`
			} `xml:"configurations>entry"`
			Enabled bool `xml:"enabled"`
		} `xml:"externalProxyConfiguration"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	st := &CharlesState{ProxyPort: doc.Proxy.Port, ExternalEnabled: doc.External.Enabled}
	for _, e := range doc.External.Entries {
		switch e.Kind {
		case "http":
			st.HTTP = e.Conf
		case "https":
			st.HTTPS = e.Conf
		}
	}
	for _, l := range doc.Proxy.SSL {
		if l.Enabled && l.Host != "" && !slices.Contains(st.SSLHosts, l.Host) {
			st.SSLHosts = append(st.SSLHosts, l.Host)
		}
	}
	return st, nil
}

func (e *ExternalProxy) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var raw struct {
		Active bool   `xml:"active"`
		Host   string `xml:"host"`
		Port   int    `xml:"port"`
	}
	if err := d.DecodeElement(&raw, &start); err != nil {
		return err
	}
	*e = ExternalProxy(raw)
	return nil
}

// PointsAt reports whether Charles forwards both HTTP and HTTPS to host:port.
func (s *CharlesState) PointsAt(host string, port int) bool {
	at := func(p ExternalProxy) bool { return p.Active && p.Host == host && p.Port == port }
	return s.ExternalEnabled && at(s.HTTP) && at(s.HTTPS)
}

func (s *CharlesState) Describe(host string, port int) string {
	switch {
	case s.PointsAt(host, port):
		return fmt.Sprintf("External Proxy → %s:%d (chain Charles → mock is on)", host, port)
	case s.ExternalEnabled:
		return fmt.Sprintf("External Proxy is on but not pointing at %s:%d", host, port)
	}
	return "External Proxy is off: Charles is not sending traffic to mock (`mock setup charles`)"
}

func CharlesRunning() bool { return exec.Command("pgrep", "-x", "Charles").Run() == nil }

// QuitCharles asks Charles to quit and waits for it to exit. Charles writes
// its config on quit, so edits must happen after this returns.
func QuitCharles(timeout time.Duration) error {
	if !CharlesRunning() {
		return nil
	}
	if out, err := exec.Command("osascript", "-e", `tell application "Charles" to quit`).CombinedOutput(); err != nil {
		return fmt.Errorf("asking Charles to quit: %v: %s", err, strings.TrimSpace(string(out)))
	}
	deadline := time.Now().Add(timeout)
	for CharlesRunning() {
		if time.Now().After(deadline) {
			return errors.New("Charles did not quit in time (is a save dialog open?)")
		}
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}

// LaunchCharles opens Charles. Right after a quit, macOS can still be tearing
// down the old instance and `open` fails, so it retries for a few seconds.
func LaunchCharles() error {
	var lastErr error
	for range 10 {
		out, err := exec.Command("open", "-a", "Charles").CombinedOutput()
		if err == nil {
			return nil
		}
		lastErr = fmt.Errorf("open -a Charles: %v: %s", err, strings.TrimSpace(string(out)))
		time.Sleep(time.Second)
		if CharlesRunning() {
			return nil
		}
	}
	return lastErr
}

// BackupFile copies path into dir with a timestamp suffix and returns the copy's path.
func BackupFile(path, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, filepath.Base(path)+"."+time.Now().Format("20060102-150405"))
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return "", err
	}
	return dst, out.Close()
}

// SetCharlesExternalProxy edits Charles's config in place. It only touches
// the externalProxyConfiguration block: it sets the HTTP and HTTPS entries to
// host:port and switches External Proxy on or off. Charles must not be running.
func SetCharlesExternalProxy(path, host string, port int, enable bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	s := string(data)
	start := strings.Index(s, "<externalProxyConfiguration>")
	end := strings.Index(s, "</externalProxyConfiguration>")
	if start < 0 || end < start {
		return fmt.Errorf("%s has no externalProxyConfiguration block", path)
	}
	block := s[start:end]
	if enable {
		for _, kind := range []string{"http", "https"} {
			if block, err = setEntry(block, kind, host, port); err != nil {
				return err
			}
		}
	}
	const confClose = "</configurations>"
	confEnd := strings.LastIndex(block, confClose) + len(confClose)
	if confEnd < len(confClose) {
		return errors.New("externalProxyConfiguration has no configurations list")
	}
	// The block-level <enabled> comes after the configurations list.
	block = block[:confEnd] + setTag(block[confEnd:], "enabled", strconv.FormatBool(enable))
	out := s[:start] + block + s[end:]
	tmp := path + ".mockctl.tmp"
	if err := os.WriteFile(tmp, []byte(out), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func setEntry(block, kind, host string, port int) (string, error) {
	re := regexp.MustCompile(`(?s)<entry>\s*<string>` + kind + `</string>\s*<mutableExternalProxyConfiguration>(.*?)</mutableExternalProxyConfiguration>`)
	loc := re.FindStringSubmatchIndex(block)
	if loc == nil {
		return "", fmt.Errorf("no %s entry in externalProxyConfiguration", kind)
	}
	inner := block[loc[2]:loc[3]]
	inner = setTag(inner, "port", strconv.Itoa(port))
	inner = setTag(inner, "host", host)
	inner = setTag(inner, "active", "true")
	return block[:loc[2]] + inner + block[loc[3]:], nil
}

// setTag replaces the value of the first <tag> in s, or inserts it as the
// first child using the indentation of the existing children.
func setTag(s, tag, val string) string {
	elem := "<" + tag + ">" + xmlText(val) + "</" + tag + ">"
	re := regexp.MustCompile(`<` + tag + `>[^<]*</` + tag + `>`)
	if loc := re.FindStringIndex(s); loc != nil {
		return s[:loc[0]] + elem + s[loc[1]:]
	}
	indent := "  "
	if m := regexp.MustCompile(`\n([ \t]*)<`).FindStringSubmatch(s); m != nil {
		indent = m[1]
	}
	return "\n" + indent + elem + s
}
