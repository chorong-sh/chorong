package config

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadTeamRequestConfig(t *testing.T) {
	t.Parallel()

	defaults := Defaults()
	if defaults.TeamRequestDispatch != PolicyOff {
		t.Fatalf("Defaults().TeamRequestDispatch = %q, want %q", defaults.TeamRequestDispatch, PolicyOff)
	}
	if defaults.TeamRequestOnce != TeamRequestOnceHead {
		t.Fatalf("Defaults().TeamRequestOnce = %q, want %q", defaults.TeamRequestOnce, TeamRequestOnceHead)
	}
	if defaults.TeamRequestDelivery != TeamRequestDeliveryAuto {
		t.Fatalf("Defaults().TeamRequestDelivery = %q, want %q", defaults.TeamRequestDelivery, TeamRequestDeliveryAuto)
	}
	if len(defaults.TeamRequestTeams) != 0 {
		t.Fatalf("Defaults().TeamRequestTeams = %v, want empty", defaults.TeamRequestTeams)
	}
	if defaults.TeamRequestPromptTemplate != "" {
		t.Fatalf("Defaults().TeamRequestPromptTemplate = %q, want empty", defaults.TeamRequestPromptTemplate)
	}

	t.Run("full valid config inline", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "prsync.config")
		mustWrite(t, cfgPath, strings.Join([]string{
			"team_request_dispatch=auto",
			"team_request_teams=acme/security, acme/perf, ACME/security",
			"team_request_prompt_template=Run pre-review for {{.Team}} on {{.Repo}}#{{.Number}} ({{.URL}}) head={{.Head}} base={{.Base}} title={{.Title}}",
			"team_request_once=pr",
			"team_request_delivery=typed",
		}, "\n")+"\n")

		got, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if got.TeamRequestDispatch != PolicyAuto {
			t.Errorf("TeamRequestDispatch = %q, want %q", got.TeamRequestDispatch, PolicyAuto)
		}
		if !slices.Equal(got.TeamRequestTeams, []string{"acme/security", "acme/perf"}) {
			t.Errorf("TeamRequestTeams = %v, want [acme/security acme/perf]", got.TeamRequestTeams)
		}
		if !strings.Contains(got.TeamRequestPromptTemplate, "{{.Team}}") {
			t.Errorf("TeamRequestPromptTemplate = %q", got.TeamRequestPromptTemplate)
		}
		if got.TeamRequestOnce != TeamRequestOncePR {
			t.Errorf("TeamRequestOnce = %q, want %q", got.TeamRequestOnce, TeamRequestOncePR)
		}
		if got.TeamRequestDelivery != TeamRequestDeliveryTyped {
			t.Errorf("TeamRequestDelivery = %q, want %q", got.TeamRequestDelivery, TeamRequestDeliveryTyped)
		}
	})

	for _, mode := range []string{TeamRequestDeliveryAuto, TeamRequestDeliveryTyped, TeamRequestDeliverySingleLine, TeamRequestDeliveryPrompt} {
		t.Run("delivery mode "+mode, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "delivery.config")
			mustWrite(t, p, "team_request_delivery="+mode+"\n")
			got, err := Load(p)
			if err != nil {
				t.Fatalf("Load(%q) unexpected error: %v", mode, err)
			}
			if got.TeamRequestDelivery != mode {
				t.Fatalf("TeamRequestDelivery = %q, want %q", got.TeamRequestDelivery, mode)
			}
		})
	}

	t.Run("dry-run with template from file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		tmplPath := filepath.Join(dir, "team_request.tmpl")
		mustWrite(t, tmplPath, "Check {{.Team}} on #{{.Number}}")
		cfgPath := filepath.Join(dir, "prsync.config")
		mustWrite(t, cfgPath, strings.Join([]string{
			"team_request_dispatch=dry-run",
			"team_request_teams=acme/security",
			"team_request_prompt_template=@" + tmplPath,
		}, "\n")+"\n")

		got, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if got.TeamRequestDispatch != PolicyDryRun {
			t.Errorf("TeamRequestDispatch = %q, want %q", got.TeamRequestDispatch, PolicyDryRun)
		}
		if got.TeamRequestOnce != TeamRequestOnceHead {
			t.Errorf("TeamRequestOnce = %q, want %q", got.TeamRequestOnce, TeamRequestOnceHead)
		}
		if got.TeamRequestPromptTemplate != "Check {{.Team}} on #{{.Number}}" {
			t.Errorf("TeamRequestPromptTemplate = %q", got.TeamRequestPromptTemplate)
		}
	})

	t.Run("off allows empty teams and template", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(t.TempDir(), "off.config")
		mustWrite(t, p, "team_request_dispatch=off\n")
		got, err := Load(p)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		if got.TeamRequestDispatch != PolicyOff {
			t.Errorf("TeamRequestDispatch = %q, want %q", got.TeamRequestDispatch, PolicyOff)
		}
	})

	for _, tc := range []struct {
		name    string
		body    string
		wantKey string
	}{
		{
			name:    "invalid team_request_dispatch",
			body:    "team_request_dispatch=on\n",
			wantKey: "team_request_dispatch",
		},
		{
			name:    "empty team_request_dispatch",
			body:    "team_request_dispatch=\n",
			wantKey: "team_request_dispatch",
		},
		{
			name:    "invalid team_request_once",
			body:    "team_request_once=round\n",
			wantKey: "team_request_once",
		},
		{
			name:    "invalid team_request_delivery",
			body:    "team_request_delivery=paste\n",
			wantKey: "team_request_delivery",
		},
		{
			name:    "invalid team_request_teams entry",
			body:    "team_request_teams=not-a-team\n",
			wantKey: "team_request_teams",
		},
		{
			name:    "auto missing prompt template",
			body:    "team_request_dispatch=auto\nteam_request_teams=acme/security\n",
			wantKey: "team_request_prompt_template",
		},
		{
			name:    "dry-run missing prompt template",
			body:    "team_request_dispatch=dry-run\nteam_request_teams=acme/security\n",
			wantKey: "team_request_prompt_template",
		},
		{
			name:    "auto missing teams",
			body:    "team_request_dispatch=auto\nteam_request_prompt_template=Check {{.Team}}\n",
			wantKey: "team_request_teams",
		},
		{
			name:    "dry-run missing teams",
			body:    "team_request_dispatch=dry-run\nteam_request_prompt_template=Check {{.Team}}\n",
			wantKey: "team_request_teams",
		},
		{
			name:    "invalid Go template syntax",
			body:    "team_request_dispatch=auto\nteam_request_teams=acme/security\nteam_request_prompt_template={{.Team\n",
			wantKey: "team_request_prompt_template",
		},
		{
			name:    "missing template file",
			body:    "team_request_prompt_template=@/nonexistent/team_request.tmpl\n",
			wantKey: "team_request_prompt_template",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "bad.config")
			mustWrite(t, p, tc.body)
			_, err := Load(p)
			var keyErr *KeyError
			if !errors.As(err, &keyErr) || keyErr.Key != tc.wantKey {
				t.Fatalf("Load(%q) error = %v, want KeyError(%s)", tc.body, err, tc.wantKey)
			}
		})
	}
}
