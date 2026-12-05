// Package remoteconfig loads the static remote configuration (Phase 5.5,
// decision D3: a file read at module start; a change needs a restart) and
// compares client versions against its minimum.
package remoteconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Config is config/remote_config.json. Everything in it is public: it is
// sent to every signed-in client.
type Config struct {
	// Oldest client build allowed online ("MAJOR.MINOR.PATCH"). Older
	// builds are refused at sign-in and session refresh; offline play is
	// never affected.
	MinClientVersion string `json:"min_client_version"`
	// Newest published build, for an optional "update available" hint.
	LatestClientVersion string `json:"latest_client_version"`
	// Store page shown with the update message.
	UpdateURL string `json:"update_url"`
	// Feature switches read by the client (e.g. "google_link").
	Features map[string]bool `json:"features"`
	// Optional message of the day; empty for none.
	Message string `json:"message"`
}

var versionRe = regexp.MustCompile(`^(\d{1,4})\.(\d{1,4})\.(\d{1,4})(?:-[0-9A-Za-z.]+)?$`)

// ParseVersion reads "MAJOR.MINOR.PATCH" with an optional "-suffix", which
// is ignored when comparing (0.5.0-phase5 counts as 0.5.0).
func ParseVersion(v string) ([3]int, error) {
	m := versionRe.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, fmt.Errorf("bad version %q", v)
	}
	var out [3]int
	for i := range out {
		out[i], _ = strconv.Atoi(m[i+1])
	}
	return out, nil
}

// Compare returns -1, 0 or 1. Both versions must parse.
func Compare(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

var (
	ErrClientVersionMissing = errors.New("client_version is required")
	ErrClientTooOld         = errors.New("client_update_required")
)

// CheckClient refuses a missing, malformed or too old client version.
func (c *Config) CheckClient(version string) error {
	if version == "" {
		return ErrClientVersionMissing
	}
	v, err := ParseVersion(version)
	if err != nil {
		return ErrClientVersionMissing
	}
	min, _ := ParseVersion(c.MinClientVersion) // validated at load
	if Compare(v, min) < 0 {
		return ErrClientTooOld
	}
	return nil
}

// Parse validates the JSON (unknown fields are an error, so a typo in a key
// cannot silently fall back to a default).
func Parse(data []byte) (*Config, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("remote config: %w", err)
	}
	min, err := ParseVersion(c.MinClientVersion)
	if err != nil {
		return nil, fmt.Errorf("remote config: min_client_version: %w", err)
	}
	if c.LatestClientVersion == "" {
		c.LatestClientVersion = c.MinClientVersion
	}
	latest, err := ParseVersion(c.LatestClientVersion)
	if err != nil {
		return nil, fmt.Errorf("remote config: latest_client_version: %w", err)
	}
	if Compare(latest, min) < 0 {
		return nil, errors.New("remote config: latest_client_version is older than min_client_version")
	}
	if c.UpdateURL != "" && !strings.HasPrefix(c.UpdateURL, "https://") {
		return nil, errors.New("remote config: update_url must be https")
	}
	if c.Features == nil {
		c.Features = map[string]bool{}
	}
	return &c, nil
}

// Load reads and validates the file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("remote config: %w", err)
	}
	return Parse(data)
}
