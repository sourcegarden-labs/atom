package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config is $ATOM_HOME/config.json. Every field is optional; no file means the defaults.
//
//	{"rules": "/srv/atom-rules", "sink": "https://ops.example/atom/events"}
type Config struct {
	// Rules: directory with types/, guards/, exporters/, judges/. Default: ATOM_HOME.
	// A relative path is relative to ATOM_HOME.
	Rules string `json:"rules,omitempty"`
	// Sink: where every ledger event goes, as JSON lines. An http(s) URL gets a POST
	// (application/x-ndjson); anything else is a shell command that reads them on stdin.
	Sink string `json:"sink,omitempty"`
}

func ReadConfig(home string) (Config, error) {
	var c Config
	b, err := os.ReadFile(filepath.Join(home, "config.json"))
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("config.json: %w", err)
	}
	if c.Rules != "" && !filepath.IsAbs(c.Rules) {
		c.Rules = filepath.Join(home, c.Rules)
	}
	return c, nil
}

// WriteConfig stores c; empty fields are left out.
func WriteConfig(home string, c Config) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // a sink command keeps its ">" readable
	enc.SetIndent("", "  ")
	enc.Encode(c)
	return os.WriteFile(filepath.Join(home, "config.json"), b.Bytes(), 0o600)
}
