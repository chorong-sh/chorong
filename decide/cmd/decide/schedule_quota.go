package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/chorong-sh/chorong/decide/tui"
)

func scheduledQuotaResets(profiles map[string]string, now func() time.Time) func(string) tui.ScheduleResets {
	if now == nil {
		now = time.Now
	}
	return func(recipient string) tui.ScheduleResets {
		profile := profiles[recipient]
		if profile == "" {
			profile = recipient
		}
		binary := os.Getenv("QUOTAPACE_BIN")
		if binary == "" {
			binary = "quotapace"
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		// The optional local command reads the selected profile's recorded usage.
		out, err := exec.CommandContext(ctx, binary, "status", "--json", "--profile="+profile).Output() //nolint:gosec // operator-configured executable
		var status *exec.ExitError
		if err != nil && (!errors.As(err, &status) || status.ExitCode() < 1 || status.ExitCode() > 3) {
			return tui.ScheduleResets{}
		}
		return decodeScheduledQuotaResetsAt(out, profile, now())
	}
}

func decodeScheduledQuotaResets(out []byte, profile string) tui.ScheduleResets {
	return decodeScheduledQuotaResetsAt(out, profile, time.Now())
}

func decodeScheduledQuotaResetsAt(out []byte, profile string, now time.Time) tui.ScheduleResets {
	var snapshot struct {
		Profiles []struct {
			Profile string `json:"profile"`
			Windows []struct {
				Window string `json:"window"`
				Latest struct {
					ResetsAt time.Time `json:"resetsAt"`
				} `json:"latest"`
			} `json:"windows"`
		} `json:"profiles"`
	}
	var resets tui.ScheduleResets
	if json.Unmarshal(out, &snapshot) != nil {
		return resets
	}
	for _, entry := range snapshot.Profiles {
		if entry.Profile != profile {
			continue
		}
		for _, window := range entry.Windows {
			switch window.Window {
			case "5h":
				if window.Latest.ResetsAt.After(now) {
					resets.FiveHour = window.Latest.ResetsAt
				}
			case "7d":
				if window.Latest.ResetsAt.After(now) {
					resets.Weekly = window.Latest.ResetsAt
				}
			}
		}
		break
	}
	return resets
}
