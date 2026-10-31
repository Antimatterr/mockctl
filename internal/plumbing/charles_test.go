package plumbing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Shape copied from a real Charles 4.6 config.
const charlesFixture = `<?xml version='1.0' encoding='UTF-8' ?>
<?charles serialisation-version='2.0' ?>
<configuration>
  <proxyConfiguration>
    <port>8888</port>
    <sslLocations>
      <locationPatterns>
        <locationMatch>
          <location>
            <host>*.example*.com</host>
          </location>
          <enabled>true</enabled>
        </locationMatch>
      </locationPatterns>
    </sslLocations>
  </proxyConfiguration>
  <externalProxyConfiguration>
    <configurations>
      <entry>
        <string>socks</string>
        <mutableExternalProxyConfiguration>
          <active>false</active>
          <requiresAuthentication>false</requiresAuthentication>
          <port>0</port>
        </mutableExternalProxyConfiguration>
      </entry>
      <entry>
        <string>http</string>
        <mutableExternalProxyConfiguration>
          <active>false</active>
          <requiresAuthentication>false</requiresAuthentication>
          <port>0</port>
        </mutableExternalProxyConfiguration>
      </entry>
      <entry>
        <string>https</string>
        <mutableExternalProxyConfiguration>
          <active>false</active>
          <requiresAuthentication>false</requiresAuthentication>
          <port>0</port>
        </mutableExternalProxyConfiguration>
      </entry>
    </configurations>
    <enabled>false</enabled>
    <alwaysBypassLocalhost>true</alwaysBypassLocalhost>
  </externalProxyConfiguration>
  <toolConfiguration/>
</configuration>
`

func TestSetCharlesExternalProxy(t *testing.T) {
	f := filepath.Join(t.TempDir(), "charles.config")
	os.WriteFile(f, []byte(charlesFixture), 0o644)

	st, err := ReadCharles(f)
	if err != nil {
		t.Fatal(err)
	}
	if st.ProxyPort != 8888 || st.ExternalEnabled || len(st.SSLHosts) != 1 {
		t.Fatalf("read = %+v", st)
	}

	if err := SetCharlesExternalProxy(f, "127.0.0.1", 8899, true); err != nil {
		t.Fatal(err)
	}
	st, err = ReadCharles(f)
	if err != nil {
		t.Fatal(err)
	}
	if !st.PointsAt("127.0.0.1", 8899) {
		t.Fatalf("after enable = %+v", st)
	}
	data, _ := os.ReadFile(f)
	s := string(data)
	if !strings.Contains(s, "<string>socks</string>\n        <mutableExternalProxyConfiguration>\n          <active>false</active>") {
		t.Error("socks entry was changed")
	}
	if !strings.Contains(s, "\n          <host>127.0.0.1</host>\n") {
		t.Errorf("host not inserted with the sibling indentation:\n%s", s)
	}
	if strings.Count(s, "<host>127.0.0.1</host>") != 2 {
		t.Error("expected host in exactly the http and https entries")
	}
	if !strings.HasSuffix(s, "  <toolConfiguration/>\n</configuration>\n") {
		t.Error("content after the block was changed")
	}

	// Enabling twice is a no-op; disabling only flips <enabled>.
	before := s
	SetCharlesExternalProxy(f, "127.0.0.1", 8899, true)
	if again, _ := os.ReadFile(f); string(again) != before {
		t.Error("second enable changed the file")
	}
	SetCharlesExternalProxy(f, "127.0.0.1", 8899, false)
	st, _ = ReadCharles(f)
	if st.ExternalEnabled || !st.HTTPS.Active {
		t.Errorf("after disable = %+v", st)
	}
}
