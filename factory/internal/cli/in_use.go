package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/pkg/pathmatch"
)

// inUseTimeout bounds the read-only store check for `factory in-use`,
// well within diskreclaim's 15-second check budget. Tests may shorten it.
var inUseTimeout = 5 * time.Second

func newInUseCmd(ctx context.Context) *cobra.Command {
	return &cobra.Command{
		Use:           "in-use <path>",
		Short:         "Check whether an active claim covers a workspace path",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return usageError{err: errors.New("in-use: missing path")}
			}
			if len(args) > 1 {
				return usageError{err: errors.New("in-use: expected one path argument")}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInUse(ctx, cmd, args[0])
		},
	}
}

func inUseFail(err error) error {
	msg := strings.ReplaceAll(err.Error(), "\r\n", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	msg = strings.ReplaceAll(msg, "\r", " ")
	return exitStatusError{code: ExitUsage, err: errors.New(strings.TrimSpace(msg))}
}

// runInUse exits 0 when an active claim covers rawPath, 1 when none does,
// and 2 on any doubt (missing/unreadable/corrupt config or store, parse error,
// unresolved claim, or timeout). It never creates or modifies the store.
func runInUse(ctx context.Context, cmd *cobra.Command, rawPath string) error {
	if ctx == nil {
		return inUseFail(errors.New("in-use: expected a context, found nil"))
	}
	target, err := pathmatch.Canonical(rawPath)
	if err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}
	cfg, err := loadConfig(cmd)
	if err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}
	dbPath, err := databasePathE(cmd)
	if err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}

	callCtx, cancel := context.WithTimeout(ctx, inUseTimeout)
	defer cancel()

	st, err := store.OpenReadOnly(callCtx, dbPath)
	if err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}
	defer func() { _ = st.Close() }()

	claims, err := st.ActiveClaims(callCtx)
	if err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}

	var doubt error
	for _, c := range claims {
		dir, skip, err := claimWorkspaceDir(cfg, c)
		if err != nil {
			if doubt == nil {
				doubt = err
			}
			continue
		}
		if skip {
			continue
		}
		canonDir, err := pathmatch.Canonical(dir)
		if err != nil {
			if doubt == nil {
				doubt = err
			}
			continue
		}
		if pathmatch.Covers(canonDir, target) {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), "in use: claim"); err != nil {
				return inUseFail(fmt.Errorf("in-use: %w", err))
			}
			return nil
		}
	}
	if doubt != nil {
		return inUseFail(fmt.Errorf("in-use: %w", doubt))
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), "not in use"); err != nil {
		return inUseFail(fmt.Errorf("in-use: %w", err))
	}
	return silentExitError{code: 1}
}

func databasePathE(cmd *cobra.Command) (string, error) {
	if cmd == nil || cmd.Root() == nil {
		return "", errors.New("database path: expected a command, found nil")
	}
	path, err := cmd.Root().PersistentFlags().GetString("db")
	if err != nil {
		return "", fmt.Errorf("read --db flag: %w", err)
	}
	if path != "" {
		return path, nil
	}
	return store.DefaultPathE(config.OSEnv())
}

// claimWorkspaceDir resolves the local workspace directory covered by active
// claim c: its worktree if set, else its local lane checkout, else its source
// checkout. Remote-lane claims are skipped because their paths live on another
// machine.
func claimWorkspaceDir(cfg *config.Config, c store.Claim) (dir string, skip bool, err error) {
	var lane config.Lane
	if c.Lane != "" {
		var ok bool
		lane, ok = cfg.LaneNamed(c.Lane)
		if !ok {
			return "", false, fmt.Errorf("active claim %s/%s references unknown lane %q", c.Source, c.ID, c.Lane)
		}
		if lane.Remote() {
			return "", true, nil
		}
	}
	if c.Worktree != "" {
		return c.Worktree, false, nil
	}
	if c.Lane != "" {
		if lane.Checkout == "" {
			return "", false, fmt.Errorf("lane %q has no checkout", c.Lane)
		}
		return lane.Checkout, false, nil
	}
	src, err := configFor(cfg, c.Source)
	if err != nil {
		return "", false, fmt.Errorf("active claim %s/%s: %w", c.Source, c.ID, err)
	}
	if src.Cwd == "" {
		return "", false, fmt.Errorf("source %q has no cwd", c.Source)
	}
	return src.Cwd, false, nil
}
