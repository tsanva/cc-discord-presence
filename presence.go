package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/tsanva/cc-discord-presence/discord"
)

const configName = "discord-presence-config.json"

type displayConfig struct {
	Details     string `json:"details"`
	ShowProject bool   `json:"showProject"`
	ShowBranch  bool   `json:"showBranch"`
	ShowModel   bool   `json:"showModel"`
	ShowTokens  bool   `json:"showTokens"`
	ShowCost    bool   `json:"showCost"`
	ShowTimer   bool   `json:"showTimer"`
}

var defaultDisplay = displayConfig{
	ShowProject: true, ShowBranch: true, ShowModel: true,
	ShowTokens: true, ShowCost: true, ShowTimer: true,
}

type displaySettings struct {
	path       string
	configured bool
	invalid    bool
}

// Once a file has been seen, even a temporary gap during an editor save
// must not restore the full card. Restart without the file to reset.
func (s *displaySettings) load() displayConfig {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) && !s.configured {
		return defaultDisplay
	}
	s.configured = true
	var cfg *displayConfig
	if err != nil || json.Unmarshal(data, &cfg) != nil || cfg == nil {
		if !s.invalid {
			fmt.Fprintln(os.Stderr, "Cannot read or parse "+configName+"; showing only Coding")
		}
		s.invalid = true
		return displayConfig{}
	}
	s.invalid = false
	return *cfg
}

func (c displayConfig) activity(session *SessionData) discord.Activity {
	details := strings.TrimSpace(c.Details)
	if c.ShowProject {
		if details == "" {
			details = "Working on"
			if session.Idle {
				details = "Idling in"
			}
		}
		details += ": " + session.ProjectName
	}
	if details == "" {
		details = "Coding"
	}
	if c.ShowBranch && session.GitBranch != "" {
		details += " (" + session.GitBranch + ")"
	}

	var parts []string
	if c.ShowModel && session.ModelName != "" {
		parts = append(parts, session.ModelName)
	}
	if c.ShowTokens {
		parts = append(parts, formatNumber(session.TotalTokens)+" tokens")
	}
	if c.ShowCost && session.CostKnown {
		parts = append(parts, fmt.Sprintf("$%.4f", session.TotalCost))
	}
	a := discord.Activity{
		Details:   details,
		State:     strings.Join(parts, " | "),
		LargeText: "Clawd Code - Discord Rich Presence for Claude Code",
	}
	if c.ShowTimer {
		a.StartTime = &session.StartTime
	}
	return a
}
