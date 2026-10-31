package settings

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestUpdateAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// By default nothing is watched and Charles's list is not imported: only hosts with a mock are decrypted.
	if c := s.Get(); c.Mode != "" || c.WatchCharles || len(c.Watch) != 0 {
		t.Fatalf("defaults = %+v", c)
	}
	if _, err := s.Update(func(c *Config) { c.Mode = "sometimes" }); err == nil {
		t.Error("an unknown mode should be rejected")
	}
	if _, err := s.Update(func(c *Config) {
		c.Mode = ModeStandalone
		c.Watch = []string{" *.Example.com ", "*.example.org, *.example.com", ""}
		c.WatchCharles = true
	}); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Mode: ModeStandalone, Watch: []string{"*.example.com", "*.example.org"}, WatchCharles: true}
	if got := s2.Get(); !reflect.DeepEqual(got, want) {
		t.Errorf("reloaded = %+v, want %+v", got, want)
	}
}
