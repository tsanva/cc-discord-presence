package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDisplayFields(t *testing.T) {
	s := &SessionData{ProjectName: "secret", GitBranch: "feature", ModelName: "Opus", TotalTokens: 123, CostKnown: true, TotalCost: 1.2, StartTime: time.Now()}
	for _, tc := range []struct {
		name           string
		cfg            displayConfig
		details, state string
	}{
		{"private", displayConfig{}, "Coding", ""},
		{"custom", displayConfig{Details: "Building something", ShowModel: true, ShowTimer: true}, "Building something", "Opus"},
		{"branch only", displayConfig{ShowBranch: true}, "Coding (feature)", ""},
		{"project only", displayConfig{ShowProject: true}, "Working on: secret", ""},
		{"prefix", displayConfig{Details: "Editing", ShowProject: true}, "Editing: secret", ""},
		{"tokens only", displayConfig{ShowTokens: true}, "Coding", "123 tokens"},
		{"cost only", displayConfig{ShowCost: true}, "Coding", "$1.2000"},
		{"no model", displayConfig{ShowTokens: true, ShowCost: true}, "Coding", "123 tokens | $1.2000"},
		{"original", defaultDisplay, "Working on: secret (feature)", "Opus | 123 tokens | $1.2000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.cfg.activity(s)
			if a.Details != tc.details || a.State != tc.state || (a.StartTime != nil) != tc.cfg.ShowTimer {
				t.Fatalf("unexpected activity: %+v", a)
			}
		})
	}
}

func TestDisplayReload(t *testing.T) {
	settings := displaySettings{path: filepath.Join(t.TempDir(), configName)}
	if settings.load() != defaultDisplay {
		t.Fatal("missing file should preserve original display")
	}
	write := func(body string, want displayConfig) {
		t.Helper()
		if err := os.WriteFile(settings.path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if got := settings.load(); got != want {
			t.Fatalf("%s: got %+v, want %+v", body, got, want)
		}
	}
	write(`{"details":"Busy","showTimer":true}`, displayConfig{Details: "Busy", ShowTimer: true})
	write(`{"showProject":true,"showCost":"no"}`, displayConfig{})
	write(`{`, displayConfig{})
	write(`null`, displayConfig{})
	write(`{}`, displayConfig{})
	write(`{"showModel":true}`, displayConfig{ShowModel: true})
	if err := os.Remove(settings.path); err != nil {
		t.Fatal(err)
	}
	if settings.load() != (displayConfig{}) {
		t.Fatal("removing a live config exposed fields")
	}
}
