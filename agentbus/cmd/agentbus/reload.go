package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

func cmdReloadConfig(ctx context.Context, args, env []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reload-config", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print reload result as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if cmd, ok := findCommand("reload-config"); ok {
				printCommandHelp(stdout, cmd)
			}
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "agentbus reload-config: unexpected arguments")
		return 2
	}

	if !hubRouted(ctx) {
		if code, routed := maybeReloadOnHub(ctx, args, env, stdout, stderr); routed {
			return code
		}
	}

	resp, err := dialBus(ctx, env, daemon.Request{Op: "reload-config"})
	if err != nil {
		fmt.Fprintf(stderr, "agentbus reload-config: %s\n", err)
		return 1
	}
	if !resp.OK {
		fmt.Fprintf(stderr, "agentbus reload-config: %s\n", resp.Error)
		return 1
	}

	var res daemon.ReloadResult
	if resp.Reload != nil {
		res = *resp.Reload
	}
	if res.Applied == nil {
		res.Applied = []string{}
	}
	if res.NeedsRestart == nil {
		res.NeedsRestart = []string{}
	}

	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			fmt.Fprintf(stderr, "agentbus reload-config: %s\n", err)
			return 1
		}
		return 0
	}

	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "agentbus reload-config: warning: %s\n", w)
	}
	if len(res.Applied) == 0 && len(res.NeedsRestart) == 0 {
		fmt.Fprintln(stdout, "config reloaded (no changes)")
		return 0
	}
	fmt.Fprintln(stdout, "config reloaded")
	if len(res.Applied) > 0 {
		fmt.Fprintf(stdout, "applied: %s\n", strings.Join(res.Applied, ", "))
	}
	if len(res.NeedsRestart) > 0 {
		fmt.Fprintf(stdout, "needs restart: %s\n", strings.Join(res.NeedsRestart, ", "))
	}
	return 0
}

// maybeReloadOnHub forwards reload-config to the hub when hub mode is active
// and no local daemon is running. When a local daemon is running (for example,
// the operator just added hub = "..." to a local daemon's config.toml), reload
// stays local so the running daemon can report hub as needs restart.
func maybeReloadOnHub(ctx context.Context, args, env []string, stdout, stderr io.Writer) (int, bool) {
	cfg, cfgErr := hubSettings(env)
	if cfgErr != nil || cfg.Hub == "" {
		return 0, false
	}
	if strings.TrimSpace(envGet(env, hubEnv)) == "" {
		if dirs, err := paths.FromEnv(env); err == nil {
			if st, checkErr := daemon.CheckInstance(dirs); checkErr == nil && st.Running {
				return 0, false
			}
		}
	}
	return reloadOnHub(ctx, cfg, args, env, stdout, stderr), true
}

func reloadOnHub(ctx context.Context, cfg config.Config, args, env []string, stdout, stderr io.Writer) int {
	tunnelled, ok, err := openTunnel(ctx, cfg, "reload-config", env, stderr)
	if err != nil && !errors.Is(err, errProtocolMismatch) {
		fmt.Fprintf(stderr, "agentbus reload-config: %s\n", err)
		return 1
	}
	if ok {
		return cmdReloadConfig(tunnelled, args, env, stdout, stderr)
	}
	return runOnHub(ctx, cfg, append([]string{"reload-config"}, args...), env, nil, stdout, stderr)
}
