package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/quotapace"
)

func runPlanRoll(args []string, store quotapace.Store, e env) error {
	fs := newFlags("plan roll", e)
	profile := fs.String("profile", "", "profile")
	window := fs.String("window", "", "window, such as 7d")
	dryRun := fs.Bool("dry-run", false, "print the plan that would start and change nothing")
	quiet := fs.Bool("quiet", false, "exit 0 quietly when there is nothing to roll yet")
	notifyCmd := fs.String("notify-cmd", "", "command run on failure with the reason on stdin; split like a shell with quotes, but no shell is run (default $QUOTAPACE_NOTIFY_CMD)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *profile == "" || *window == "" {
		return usageErr("plan roll needs --profile and --window")
	}
	if err := quotapace.CheckProfileName(*profile); err != nil {
		return usageErr("%v", err)
	}
	if _, err := quotapace.WindowLength(*window); err != nil {
		return usageErr("--window: %v", err)
	}
	argv, err := notifyArgv(*notifyCmd, e)
	if err != nil {
		return err
	}

	res, err := store.RollPlan(*profile, quotapace.RollOptions{
		Window: *window,
		DryRun: *dryRun,
	}, e.now())
	if err != nil {
		msg := fmt.Sprintf("%s %s: plan roll failed: %v", *profile, *window, err)
		if !*dryRun && len(argv) > 0 {
			if nerr := e.notify(argv, msg+"\n"); nerr != nil {
				err = errors.Join(err, nerr)
			}
		}
		return fmt.Errorf("plan roll: %w", err)
	}
	if !res.Rolled {
		if !*quiet {
			fmt.Fprintf(e.stdout, "%s %s: nothing to roll (resets at %s)\n", *profile, *window, res.OldResetsAt.UTC().Format(time.RFC3339))
		}
		return nil
	}
	if res.DryRun {
		fmt.Fprintf(e.stdout, "%s %s: dry-run: would roll plan %s\n", *profile, *window, formatRolledPlan(res))
		return nil
	}
	fmt.Fprintf(e.stdout, "%s %s: rolled plan %s\n", *profile, *window, formatRolledPlan(res))
	return nil
}

func formatRolledPlan(res quotapace.RollResult) string {
	p := res.Plan
	details := []string{
		fmt.Sprintf("old resetsAt %s", res.OldResetsAt.UTC().Format(time.RFC3339)),
		fmt.Sprintf("amber +%g", p.Amber),
	}
	if len(p.Clocks) > 0 {
		details = append(details, "checkpoints "+strings.Join(p.Clocks, ","))
	} else if p.Every != "" {
		details = append(details, "every "+p.Every)
	}
	tz := p.TZ
	if tz == "" {
		tz = "UTC"
	}
	details = append(details, "tz "+tz)
	return fmt.Sprintf("%.0f%% at %s to %g%% at %s (%s)",
		p.Baseline, p.BaselineAt.UTC().Format(time.RFC3339),
		p.Target, p.ResetsAt.UTC().Format(time.RFC3339),
		strings.Join(details, ", "))
}
