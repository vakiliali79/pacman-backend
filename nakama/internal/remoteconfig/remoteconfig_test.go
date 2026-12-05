package remoteconfig

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseVersion(t *testing.T) {
	ok := map[string][3]int{"0.5.0": {0, 5, 0}, "1.12.3": {1, 12, 3}, "0.5.0-phase5": {0, 5, 0}, "0.3.0-rc.1": {0, 3, 0}}
	for s, want := range ok {
		got, err := ParseVersion(s)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "1", "1.2", "1.2.3.4", "v1.2.3", "1.2.x", "1.2.3-", " 1.2.3", "12345.0.0"} {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("ParseVersion(%q) accepted", s)
		}
	}
}

func TestCheckClient(t *testing.T) {
	c, err := Parse([]byte(`{"min_client_version":"0.5.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]error{
		"0.5.0": nil, "0.5.0-phase5": nil, "0.5.1": nil, "0.10.0": nil, "1.0.0": nil,
		"0.4.9": ErrClientTooOld, "0.4.1": ErrClientTooOld,
		"": ErrClientVersionMissing, "abc": ErrClientVersionMissing,
	}
	for v, want := range cases {
		if got := c.CheckClient(v); got != want {
			t.Errorf("CheckClient(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, s := range []string{
		`{}`,
		`{"min_client_version":"0.5"}`,
		`{"min_client_version":"0.5.0","latest_client_version":"0.4.0"}`,
		`{"min_client_version":"0.5.0","update_url":"http://x"}`,
		`{"min_client_version":"0.5.0","min_version":"1.0.0"}`, // typo'd key
		`{"min_client_version":"0.5.0","features":{"google_link":"yes"}}`,
		`not json`,
	} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("Parse accepted %s", s)
		}
	}
	c, err := Parse([]byte(`{"min_client_version":"0.5.0"}`))
	if err != nil || c.LatestClientVersion != "0.5.0" || c.Features == nil {
		t.Fatalf("defaults: %+v %v", c, err)
	}
}

// The committed config file must load.
func TestRepositoryConfig(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(here), "..", "..", "..", "config", "remote_config.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Features["google_link"] {
		t.Fatal("google_link must stay off until Google credentials exist (decision D4)")
	}
}
