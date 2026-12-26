package config

import (
	"fmt"
	"strings"
	"text/template"
	"unicode"
)

// TeamRequestOnce values controlling how often a team-request prompt is sent.
const (
	TeamRequestOnceHead = "head"
	TeamRequestOncePR   = "pr"
)

// TeamRequestDelivery values controlling how team-request prompts are delivered.
const (
	TeamRequestDeliveryAuto       = "auto"
	TeamRequestDeliveryTyped      = "typed"
	TeamRequestDeliverySingleLine = "single-line"
	TeamRequestDeliveryPrompt     = "prompt"
)

func applyTeamRequestKey(cfg *Config, key, val string) error {
	switch key {
	case "team_request_dispatch":
		cfg.TeamRequestDispatch = strings.TrimSpace(val)
		return nil
	case "team_request_teams":
		teams, err := parseTeamRequestTeams(val)
		if err != nil {
			return err
		}
		cfg.TeamRequestTeams = teams
		return nil
	case "team_request_prompt_template":
		text, err := resolvePrompt(key, val)
		if err != nil {
			return err
		}
		cfg.TeamRequestPromptTemplate = text
		return nil
	case "team_request_once":
		cfg.TeamRequestOnce = strings.TrimSpace(val)
		return nil
	case "team_request_delivery":
		cfg.TeamRequestDelivery = strings.TrimSpace(val)
		return nil
	default:
		return nil
	}
}

func validateTeamRequest(c Config) error {
	switch c.TeamRequestDispatch {
	case PolicyOff, PolicyDryRun, PolicyAuto:
	default:
		return &KeyError{
			Key:    "team_request_dispatch",
			Reason: fmt.Sprintf("invalid mode %q (want off, dry-run, or auto)", c.TeamRequestDispatch),
		}
	}
	switch c.TeamRequestOnce {
	case TeamRequestOnceHead, TeamRequestOncePR:
	default:
		return &KeyError{
			Key:    "team_request_once",
			Reason: fmt.Sprintf("invalid value %q (want head or pr)", c.TeamRequestOnce),
		}
	}
	switch c.TeamRequestDelivery {
	case TeamRequestDeliveryAuto, TeamRequestDeliveryTyped, TeamRequestDeliverySingleLine, TeamRequestDeliveryPrompt:
	default:
		return &KeyError{
			Key:    "team_request_delivery",
			Reason: fmt.Sprintf("invalid value %q (want auto, typed, single-line, or prompt)", c.TeamRequestDelivery),
		}
	}
	for _, team := range c.TeamRequestTeams {
		if !repoPattern.MatchString(team) {
			return &KeyError{Key: "team_request_teams", Reason: fmt.Sprintf("invalid team %q (want org/slug)", team)}
		}
	}
	if c.TeamRequestPromptTemplate != "" {
		if _, err := template.New("team_request_prompt_template").Parse(c.TeamRequestPromptTemplate); err != nil {
			return &KeyError{Key: "team_request_prompt_template", Reason: fmt.Sprintf("invalid template: %v", err)}
		}
	}
	if c.TeamRequestDispatch == PolicyDryRun || c.TeamRequestDispatch == PolicyAuto {
		if len(c.TeamRequestTeams) == 0 {
			return &KeyError{
				Key:    "team_request_teams",
				Reason: "must be non-empty when team_request_dispatch is dry-run or auto",
			}
		}
		if strings.TrimSpace(c.TeamRequestPromptTemplate) == "" {
			return &KeyError{
				Key:    "team_request_prompt_template",
				Reason: "must be non-empty when team_request_dispatch is dry-run or auto",
			}
		}
	}
	return nil
}

func parseTeamRequestTeams(val string) ([]string, error) {
	if strings.TrimSpace(val) == "" {
		return nil, nil
	}
	fields := strings.FieldsFunc(val, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	var out []string
	seen := make(map[string]struct{}, len(fields))
	for _, team := range fields {
		if !repoPattern.MatchString(team) {
			return nil, &KeyError{Key: "team_request_teams", Reason: fmt.Sprintf("invalid team %q (want org/slug)", team)}
		}
		norm := strings.ToLower(team)
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, team)
	}
	return out, nil
}
