package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
	executor "github.com/jaeyeom/go-cmdexec"
	"golang.org/x/sys/unix"
)

func TestPeekScanJSONLeadingWhitespace(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(scan.Document{
		GeneratedAt:       "2026-01-01T09:00:00Z",
		Author:            "alice",
		Repos:             []string{"acme/widgets"},
		PRs:               []scan.PR{{Repo: "acme/widgets", Number: 123, Unaddressed: true}},
		InaccessibleRepos: []string{},
		Warnings:          []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, isJSON, err := peekScanJSON(strings.NewReader("  \n" + string(raw)))
	if err != nil {
		t.Fatalf("peekScanJSON() error = %v", err)
	}
	if !isJSON {
		t.Fatal("isJSON = false, want true")
	}
	if doc.Author != "alice" || len(doc.PRs) != 1 || doc.PRs[0].Number != 123 {
		t.Fatalf("doc = %+v", doc)
	}
}

func TestPeekScanJSONDecodeError(t *testing.T) {
	t.Parallel()

	_, isJSON, err := peekScanJSON(strings.NewReader("  \n{not-json"))
	if err == nil {
		t.Fatal("error = nil, want decode error")
	}
	if !isJSON {
		t.Fatal("isJSON = false, want true so CLI fails loud")
	}
}

func TestPeekScanJSONNonJSONFallsBack(t *testing.T) {
	t.Parallel()

	_, isJSON, err := peekScanJSON(strings.NewReader("not json"))
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if isJSON {
		t.Fatal("isJSON = true, want false (internal scan)")
	}
}

func TestPeekScanJSONEmpty(t *testing.T) {
	t.Parallel()

	_, isJSON, err := peekScanJSON(strings.NewReader(""))
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if isJSON {
		t.Fatal("empty stdin should fall back to internal scan")
	}
}

func TestStdinIsScanSource(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		r.Close()
		w.Close()
	})
	if !stdinIsScanSource(r) {
		t.Fatal("pipe must be a scan source")
	}
	regular, err := os.CreateTemp(t.TempDir(), "scan-*.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { regular.Close() })
	if !stdinIsScanSource(regular) {
		t.Fatal("regular file must be a scan source")
	}
	if stdinIsScanSource(nil) {
		t.Fatal("nil stdin must not be a scan source")
	}
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devNull.Close() })
	if stdinIsScanSource(devNull) {
		t.Fatal("/dev/null must not be a scan source")
	}
}

func TestReadStdinScanDoesNotBlockOnSocket(t *testing.T) {
	t.Parallel()

	for _, wantStdin := range []bool{false, true} {
		t.Run(fmt.Sprintf("wantStdin=%v", wantStdin), func(t *testing.T) {
			t.Parallel()
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			f := os.NewFile(uintptr(fds[0]), "stdin-socket")
			peer := os.NewFile(uintptr(fds[1]), "stdin-socket-peer")
			t.Cleanup(func() {
				f.Close()
				peer.Close()
			})

			type result struct {
				fromStdin bool
				err       error
			}
			ch := make(chan result, 1)
			go func() {
				_, fromStdin, err := readStdinScan(f, wantStdin)
				ch <- result{fromStdin: fromStdin, err: err}
			}()
			select {
			case got := <-ch:
				if got.err != nil {
					t.Fatalf("error = %v", got.err)
				}
				if got.fromStdin {
					t.Fatal("socket stdin treated as scan document")
				}
			case <-time.After(time.Second):
				t.Fatal("readStdinScan blocked on idle socket stdin")
			}
		})
	}
}

func TestDispatchBadPR(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--pr", "not-a-pr"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "invalid --pr") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestDispatchPRAndAll(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--pr", "acme/widgets#1", "--all"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "cannot combine --pr and --all") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchWithoutStdinFlagIgnoresPipedJSON(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")

	piped := stdinEligibleDoc()
	piped.PRs[0].Repo = "other/repo"
	piped.PRs[0].Number = 999
	restore := swapStdin(t, string(mustScanJSON(t, piped)))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Repo != "acme/widgets" || got.Results[0].Number != 123 {
		t.Fatalf("used piped stdin without --stdin: %+v", got.Results)
	}
	if !strings.Contains(got.Results[0].RenderedPrompt, "State: open.") {
		t.Fatalf("rendered_prompt = %q, want State: open.", got.Results[0].RenderedPrompt)
	}
}

func TestDispatchStdinJSONDryRun(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	sentinel := filepath.Join(t.TempDir(), "prompt")
	t.Setenv("HERDR_FAKE_PROMPT_SENTINEL", sentinel)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + statePath,
	}, "\n")+"\n")

	raw := mustScanJSON(t, stdinEligibleDoc())
	restore := swapStdin(t, "  \n"+string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if !got.DryRun {
		t.Fatal("dry_run = false, want true")
	}
	if len(got.Results) != 1 {
		t.Fatalf("results = %+v", got.Results)
	}
	if got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("action = %q, want would_dispatch", got.Results[0].Action)
	}
	if got.Results[0].RenderedPrompt == "" {
		t.Fatal("rendered_prompt empty")
	}
	if _, err := os.Stat(sentinel); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("agent prompt was invoked")
	}
	if _, err := os.Stat(statePath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("state_file was written on dry-run")
	}
}

func TestDispatchDryRunStripsCommentBoilerplate(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	patterns := filepath.Join(t.TempDir(), "strip.txt")
	if err := os.WriteFile(patterns, []byte("(?m)^Reply with /apply\\.$\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
		"comment_strip_patterns=@" + patterns,
	}, "\n")+"\n")

	doc := stdinEligibleDoc()
	doc.PRs[0].BlockingComments[0].Body = "Fix the nil check.\n\nReply with /apply."
	restore := swapStdin(t, string(mustScanJSON(t, doc)))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if !got.DryRun || len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("results = %+v, want dry-run would_dispatch", got.Results)
	}
	prompt := got.Results[0].RenderedPrompt
	if !strings.Contains(prompt, "Fix the nil check.") || strings.Contains(prompt, "Reply with /apply.") {
		t.Fatalf("dry-run prompt = %q", prompt)
	}
}

func TestDispatchInvalidStripPatternExitsUsage(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	patterns := filepath.Join(t.TempDir(), "strip.txt")
	if err := os.WriteFile(patterns, []byte("# keep\n\n(?i)ok\n[bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
		"comment_strip_patterns=@" + patterns,
	}, "\n")+"\n")

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q stdout=%q", code, ExitUsage, stderr.String(), stdout.String())
	}
	msg := stderr.String()
	if !strings.Contains(msg, "comment_strip_patterns") || !strings.Contains(msg, "line 4") || !strings.Contains(msg, "[bad") {
		t.Fatalf("stderr = %q, want key, line 4, and [bad", msg)
	}
}

func TestDispatchStdinDecodeError(t *testing.T) {
	restore := swapStdin(t, "  \n{not json")
	defer restore()
	cfgPath := writeScanConfig(t, "author=alice\nrepos=acme/widgets\nstate_file="+filepath.Join(t.TempDir(), "s.json")+"\n")
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "stdin scan JSON") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchRebaseAddressedWouldDispatch(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	doc := stdinEligibleDoc()
	doc.PRs[0].Unaddressed = false
	doc.PRs[0].BlockingComments = nil
	doc.PRs[0].Head = "fix-widget"
	doc.PRs[0].Base = "main"
	raw := mustScanJSON(t, doc)
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--rebase", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("results = %+v, want would_dispatch", got.Results)
	}
	if !strings.Contains(got.Results[0].RenderedPrompt, "Check out fix-widget") {
		t.Fatalf("rendered_prompt = %q", got.Results[0].RenderedPrompt)
	}
	if strings.Contains(got.Results[0].RenderedPrompt, "unresolved review comments") {
		t.Fatalf("used comment template: %q", got.Results[0].RenderedPrompt)
	}
}

func TestDispatchCIFixAddressedWouldDispatch(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	doc := stdinEligibleDoc()
	doc.PRs[0].Unaddressed = false
	doc.PRs[0].BlockingComments = nil
	doc.PRs[0].Head = "fix-widget"
	doc.PRs[0].Base = "main"
	raw := mustScanJSON(t, doc)
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--ci-fix", "--hint", "job X failed", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("results = %+v, want would_dispatch", got.Results)
	}
	if !strings.Contains(got.Results[0].RenderedPrompt, "Check out fix-widget") {
		t.Fatalf("rendered_prompt = %q", got.Results[0].RenderedPrompt)
	}
	if !strings.Contains(got.Results[0].RenderedPrompt, "job X failed") {
		t.Fatalf("missing hint: %q", got.Results[0].RenderedPrompt)
	}
	if strings.Contains(got.Results[0].RenderedPrompt, "unresolved review comments") {
		t.Fatalf("used comment template: %q", got.Results[0].RenderedPrompt)
	}
	if strings.Contains(got.Results[0].RenderedPrompt, "--force-with-lease") {
		t.Fatalf("used rebase template: %q", got.Results[0].RenderedPrompt)
	}
}

func TestDispatchPromptSuffixFlagOverridesConfig(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
		"dispatch_prompt_suffix=\"NOTICE: from config\"",
	}, "\n")+"\n")
	doc := stdinEligibleDoc()
	doc.PRs[0].Unaddressed = false
	doc.PRs[0].BlockingComments = nil
	raw := mustScanJSON(t, doc)
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--rebase", "--prompt-suffix", "NOTICE: from flag", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("results = %+v, want would_dispatch", got.Results)
	}
	prompt := got.Results[0].RenderedPrompt
	if !strings.HasSuffix(prompt, "\n\nNOTICE: from flag") {
		t.Fatalf("rendered_prompt does not end with flag suffix: %q", prompt)
	}
	if strings.Contains(prompt, "from config") {
		t.Fatalf("config suffix not overridden: %q", prompt)
	}
}

func TestDispatchCIFixAndRebase(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--ci-fix", "--rebase"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "cannot combine --ci-fix and --rebase") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchMergeExclusiveFlags(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		args []string
		want string
	}{
		{args: []string{"dispatch", "--merge", "--rebase"}, want: "cannot combine --merge and --rebase"},
		{args: []string{"dispatch", "--merge", "--ci-fix"}, want: "cannot combine --ci-fix and --merge"},
	} {
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), tt.args, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitUsage {
			t.Fatalf("%v: exit = %d, want %d, stderr=%q", tt.args, code, ExitUsage, stderr.String())
		}
		if !strings.Contains(stderr.String(), tt.want) {
			t.Fatalf("%v: stderr = %q, want %q", tt.args, stderr.String(), tt.want)
		}
	}
}

func TestDispatchMergeAddressedWouldDispatchWithSuffix(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	doc := stdinEligibleDoc()
	doc.PRs[0].Unaddressed = false
	doc.PRs[0].BlockingComments = nil
	doc.PRs[0].Head = "fix-widget"
	doc.PRs[0].Base = "main"
	restore := swapStdin(t, string(mustScanJSON(t, doc)))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--merge", "--prompt-suffix", "Merge, do not force-push.", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch || got.Results[0].Kind != dispatch.KindMerge {
		t.Fatalf("results = %+v, want would_dispatch merge", got.Results)
	}
	prompt := got.Results[0].RenderedPrompt
	if !strings.Contains(prompt, "Merge origin/main into fix-widget") || !strings.HasSuffix(prompt, "\n\nMerge, do not force-push.") {
		t.Fatalf("rendered_prompt = %q", prompt)
	}
}

func TestDispatchRebaseRefusesContradictingSuffix(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	for _, tt := range []struct {
		name   string
		cfg    string
		args   []string
		phrase string
	}{
		{name: "flag merge", args: []string{"--prompt-suffix", "Merge the base branch and push normally."}, phrase: "merge"},
		{name: "flag force", args: []string{"--force", "--prompt-suffix", "Do not force-push."}, phrase: "do not force-push"},
		{name: "config", cfg: "dispatch_prompt_suffix=\"No force pushing\"", phrase: "no force"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lines := []string{
				"herdr_bin=" + herdrBin,
				"author=alice",
				"state_file=" + filepath.Join(t.TempDir(), "state.json"),
			}
			if tt.cfg != "" {
				lines = append(lines, tt.cfg)
			}
			cfgPath := writeScanConfig(t, strings.Join(lines, "\n")+"\n")
			args := append([]string{"dispatch", "--rebase", "--pr", "acme/widgets#123", "--config", cfgPath}, tt.args...)
			var stdout, stderr bytes.Buffer
			code := Execute(context.Background(), args, &stdout, &stderr, executor.NewBasicExecutor())
			if code != ExitUsage {
				t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
			}
			msg := stderr.String()
			if !strings.Contains(msg, "--merge") || !strings.Contains(msg, `dispatch_catchup = "merge"`) || !strings.Contains(msg, strconvQuote(tt.phrase)) {
				t.Fatalf("stderr = %q", msg)
			}
		})
	}
}

func strconvQuote(s string) string { return `"` + s + `"` }

func TestDispatchHintRequiresCIFix(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--hint", "job X failed"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q", code, ExitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--hint requires --ci-fix") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchAddressedWithoutRebaseIsSkipped(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	doc := stdinEligibleDoc()
	doc.PRs[0].Unaddressed = false
	doc.PRs[0].BlockingComments = nil
	raw := mustScanJSON(t, doc)
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionSkippedAddressed {
		t.Fatalf("results = %+v, want skipped_addressed", got.Results)
	}
}

func TestDispatchAuthorLastThreadByDispatchThreadsConfig(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	threadsPath := filepath.Join(t.TempDir(), "author-last-threads.json")
	threadsJSON := `{
  "data": {
    "repository": {
      "pullRequest": {
        "reviewThreads": {
          "pageInfo": {"hasNextPage": false, "endCursor": null},
          "nodes": [
            {
              "id": "PRRT_author_last",
              "isResolved": false,
              "comments": {
                "nodes": [
                  {
                    "id": "PRRC_author_last",
                    "author": {"login": "alice"},
                    "path": "src/widget.go",
                    "line": 42,
                    "url": "https://github.com/acme/widgets/pull/123#discussion_r99",
                    "body": "Author reply but still unresolved."
                  }
                ]
              }
            }
          ]
        }
      }
    }
  }
}`
	if err := os.WriteFile(threadsPath, []byte(threadsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", threadsPath)

	for _, tc := range []struct {
		name       string
		configLine string
		wantAction string
	}{
		{
			name:       "default skips author-last thread as skipped_addressed",
			configLine: "",
			wantAction: dispatch.ActionSkippedAddressed,
		},
		{
			name:       "unaddressed skips author-last thread as skipped_addressed",
			configLine: "dispatch_threads=unaddressed",
			wantAction: dispatch.ActionSkippedAddressed,
		},
		{
			name:       "unresolved dispatches author-last thread",
			configLine: "dispatch_threads=unresolved",
			wantAction: dispatch.ActionDispatched,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := []string{}
			if tc.configLine != "" {
				extra = append(extra, tc.configLine)
			}
			statePath := filepath.Join(t.TempDir(), "state.json")
			cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath, extra...)

			var stdout, stderr bytes.Buffer
			code := Execute(context.Background(), []string{"dispatch", "--config", cfgPath, "--go"}, &stdout, &stderr, executor.NewBasicExecutor())
			if code != ExitOK {
				t.Fatalf("dispatch --go exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
			}
			got := decodeDispatch(t, stdout.Bytes())
			if len(got.Results) != 1 || got.Results[0].Action != tc.wantAction {
				t.Fatalf("dispatch --go results = %+v, want action %q", got.Results, tc.wantAction)
			}
			if tc.wantAction == dispatch.ActionDispatched && !strings.Contains(got.Results[0].RenderedPrompt, "Author reply but still unresolved.") {
				t.Fatalf("rendered_prompt = %q, want author-last comment body", got.Results[0].RenderedPrompt)
			}

			// Verify loop uses the same dispatch_threads setting on a fresh state dir.
			loopStatePath := filepath.Join(t.TempDir(), "state.json")
			loopCfgPath := writeLiveConfig(t, ghBin, herdrBin, loopStatePath, extra...)
			res := runSingleLoopRound(t, loopCfgPath)
			if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Action != tc.wantAction {
				t.Fatalf("loop dispatch results = %+v, want action %q", res.Dispatch.Results, tc.wantAction)
			}
		})
	}
}

func TestDispatchAndLoopSkipPRResolvedSinceScan(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	resolvedFile := filepath.Join(t.TempDir(), "resolved-threads.json")
	writeFile(t, resolvedFile, `{
  "data": {
    "repository": {
      "pullRequest": {
        "reviewThreads": {
          "pageInfo": {"hasNextPage": false, "endCursor": null},
          "nodes": [
            {
              "id": "PRRT_widget",
              "isResolved": true,
              "comments": {
                "nodes": [
                  {
                    "id": "PRRC_widget",
                    "author": {"login": "reviewer-login"},
                    "path": "src/widget.go",
                    "line": 42,
                    "url": "https://github.com/acme/widgets/pull/123#discussion_r1",
                    "body": "Fixed and resolved."
                  }
                ]
              }
            }
          ]
        }
      }
    }
  }
}`)

	makeFlipGH := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		countFile := filepath.Join(dir, "thread-calls")
		wrapper := filepath.Join(dir, "gh-flip.sh")
		writeExec(t, wrapper, fmt.Sprintf(`#!/bin/sh
set -eu
if [ "${1-}" = "api" ] && [ "${2-}" = "graphql" ]; then
  case "$*" in
    *reviewThreads*)
      case "$*" in
        *reviews*|*defaultBranchRef*|*HEAD_REF_FORCE_PUSHED_EVENT*|*requestedReviewer*|*committedDate*|*associatedPullRequests*)
          ;;
        *)
          if [ -f %q ]; then
            cat %q
            exit 0
          fi
          : > %q
          ;;
      esac
      ;;
  esac
fi
exec %q "$@"
`, countFile, resolvedFile, countFile, ghBin))
		return wrapper
	}

	t.Run("dispatch --go skips PR resolved between scan and dispatch", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "prompted")
		t.Setenv("HERDR_FAKE_PROMPT_SENTINEL", sentinel)
		cfgPath := writeLiveConfig(t, makeFlipGH(t), herdrBin, filepath.Join(t.TempDir(), "state.json"))

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{"dispatch", "--config", cfgPath, "--go"}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("dispatch --go exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		if _, err := os.Stat(sentinel); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("agent prompt was invoked for PR resolved since scan")
		}
		got := decodeDispatch(t, stdout.Bytes())
		if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionSkippedThreadsResolved {
			t.Fatalf("results = %+v, want %q", got.Results, dispatch.ActionSkippedThreadsResolved)
		}
	})

	t.Run("loop records skipped_threads_resolved_since_scan in round result", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "prompted")
		t.Setenv("HERDR_FAKE_PROMPT_SENTINEL", sentinel)
		cfgPath := writeLiveConfig(t, makeFlipGH(t), herdrBin, filepath.Join(t.TempDir(), "state.json"))

		res := runSingleLoopRound(t, cfgPath)
		if _, err := os.Stat(sentinel); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("agent prompt was invoked in loop for PR resolved since scan")
		}
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Action != dispatch.ActionSkippedThreadsResolved {
			t.Fatalf("loop dispatch results = %+v, want %q", res.Dispatch.Results, dispatch.ActionSkippedThreadsResolved)
		}
		if res.Skips[dispatch.ActionSkippedThreadsResolved] != 1 {
			t.Fatalf("loop skips = %+v, want %s=1", res.Skips, dispatch.ActionSkippedThreadsResolved)
		}
		if res.DispatchCount() != 0 {
			t.Fatalf("loop DispatchCount = %d, want 0", res.DispatchCount())
		}
	})
}

func TestDispatchNotFoundPR(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	raw := mustScanJSON(t, stdinEligibleDoc())
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"dispatch", "--stdin", "--config", cfgPath,
		"--pr", "acme/widgets#123",
		"--pr", "acme/missing#9",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 2 {
		t.Fatalf("len(results) = %d, want 2 (never drop)", len(got.Results))
	}
	actions := map[string]string{}
	for _, r := range got.Results {
		actions[r.Repo] = r.Action
	}
	if actions["acme/missing"] != dispatch.ActionSkippedNotFound {
		t.Fatalf("actions = %v", actions)
	}
	if actions["acme/widgets"] != dispatch.ActionWouldDispatch {
		t.Fatalf("actions = %v", actions)
	}
}

func TestDispatchPRFetchesOnlyTargets(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	viewLog := filepath.Join(t.TempDir(), "view.log")
	t.Setenv("GH_FAKE_VIEW_LOG", viewLog)
	t.Setenv("GH_FAKE_LIST_FAIL", "1")
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/unrelated",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"dispatch", "--config", cfgPath,
		"--pr", "acme/widgets#123",
		"--pr", "acme/missing#9",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(got.Results))
	}
	actions := map[string]string{}
	for _, r := range got.Results {
		actions[fmt.Sprintf("%s#%d", r.Repo, r.Number)] = r.Action
	}
	if actions["acme/widgets#123"] != dispatch.ActionWouldDispatch {
		t.Fatalf("actions = %v, stderr=%q", actions, stderr.String())
	}
	if actions["acme/missing#9"] != dispatch.ActionSkippedNotFound {
		t.Fatalf("actions = %v", actions)
	}
	raw, err := os.ReadFile(viewLog)
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if !strings.Contains(log, "num=123") || !strings.Contains(log, "owner=acme") || !strings.Contains(log, "repo=widgets") {
		t.Fatalf("view log = %q", log)
	}
	if !strings.Contains(log, "num=9") || !strings.Contains(log, "repo=missing") {
		t.Fatalf("view log = %q", log)
	}
}

func TestDispatchEmptyStdinPRFetchesTargets(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	viewLog := filepath.Join(t.TempDir(), "view.log")
	t.Setenv("GH_FAKE_VIEW_LOG", viewLog)
	t.Setenv("GH_FAKE_LIST_FAIL", "1")
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/unrelated",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	restore := swapStdin(t, "")
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"dispatch", "--stdin", "--config", cfgPath, "--pr", "acme/widgets#123",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	raw, err := os.ReadFile(viewLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "num=123") || !strings.Contains(string(raw), "repo=widgets") {
		t.Fatalf("view log = %q", raw)
	}
}

func TestDispatchAllStillFullScans(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	t.Setenv("GH_FAKE_LIST_FAIL", "1")
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--all", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code == ExitOK {
		t.Fatalf("exit = 0, want full scan to fail, stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "pr list should not run") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchStdinDoesNotViewPRs(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	viewLog := filepath.Join(t.TempDir(), "view.log")
	t.Setenv("GH_FAKE_VIEW_LOG", viewLog)
	t.Setenv("GH_FAKE_LIST_FAIL", "1")
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	raw := mustScanJSON(t, stdinEligibleDoc())
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"dispatch", "--stdin", "--config", cfgPath, "--pr", "acme/widgets#123",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if _, err := os.Stat(viewLog); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("pull request view ran despite a stdin scan document")
	}
}

func TestDispatchDoesNotInvokePromptOnInternalScan(t *testing.T) {
	ghBin, herdrBin := fixtureBins(t)
	sentinel := filepath.Join(t.TempDir(), "prompt")
	t.Setenv("HERDR_FAKE_PROMPT_SENTINEL", sentinel)
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 1 || got.Results[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("results = %+v", got.Results)
	}
	if _, err := os.Stat(sentinel); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("agent prompt was invoked")
	}
}

func TestDispatchHerdrMissing(t *testing.T) {
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=prsync-test-missing-gh",
		"herdr_bin=prsync-test-missing-herdr",
		"author=alice",
		"repos=acme/widgets",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")
	raw := mustScanJSON(t, stdinEligibleDoc())
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitPrecondition {
		t.Fatalf("exit = %d, want %d, stderr=%q stdout=%q", code, ExitPrecondition, stderr.String(), stdout.String())
	}
	if !strings.Contains(stderr.String(), "herdr") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDispatchCorruptState(t *testing.T) {
	_, herdrBin := fixtureBins(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeScanConfig(t, strings.Join([]string{
		"herdr_bin=" + herdrBin,
		"author=alice",
		"state_file=" + statePath,
	}, "\n")+"\n")
	raw := mustScanJSON(t, stdinEligibleDoc())
	restore := swapStdin(t, string(raw))
	defer restore()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d, stderr=%q stdout=%q", code, ExitUsage, stderr.String(), stdout.String())
	}
}

func TestDispatchTwoPRsOneLabelSkipsBothAndListsPRs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	realGH, herdrBin := fixtureBins(t)
	ghWrapper := filepath.Join(t.TempDir(), "gh-wrapper.sh")
	writeExec(t, ghWrapper, fmt.Sprintf(`#!/bin/sh
set -eu
if [ "${1-} ${2-}" = "api graphql" ]; then
  case "$*" in
    *requestedReviewer*)
      case "$*" in
        *'search(query:'*) ;;
        *)
          cat <<'EOF'
{"data":{"repository":{"pullRequest":{"number":10,"title":"[PROJ-123] PR","url":"https://github.com/acme/widgets/pull/10","state":"OPEN","baseRefName":"main","headRefName":"fix-10","headRefOid":"sha10","updatedAt":"2026-01-01T10:00:00Z","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","isDraft":false,"reviewDecision":"APPROVED","reviewRequests":{"nodes":[]},"statusCheckRollup":{"state":"SUCCESS","contexts":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}}}}}}
EOF
          exit 0
          ;;
      esac
      ;;
  esac
fi
exec %q "$@"
`, realGH))
	searchFile := filepath.Join(t.TempDir(), "open-pr-search.json")
	writeFile(t, searchFile, `{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 10,
          "title": "[PROJ-123] First PR",
          "url": "https://github.com/acme/widgets/pull/10",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-10",
          "headRefOid": "sha10",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "CLEAN",
          "isDraft": false,
          "reviewDecision": "APPROVED",
          "reviewRequests": {"nodes": []}
        },
        {
          "number": 11,
          "title": "[PROJ-123] Second PR",
          "url": "https://github.com/acme/widgets/pull/11",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-11",
          "headRefOid": "sha11",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "CLEAN",
          "isDraft": false,
          "reviewDecision": "APPROVED",
          "reviewRequests": {"nodes": []}
        }
      ]
    }
  }
}`)
	t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchFile)
	sentinel := filepath.Join(t.TempDir(), "prompt")
	t.Setenv("HERDR_FAKE_PROMPT_SENTINEL", sentinel)

	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghWrapper,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"gate_poll_ms=1",
		"state_file=" + filepath.Join(t.TempDir(), "state.json"),
	}, "\n")+"\n")

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"dispatch", "--go", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if _, err := os.Stat(sentinel); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("agent prompt was invoked despite ambiguous tab label")
	}
	got := decodeDispatch(t, stdout.Bytes())
	if len(got.Results) != 2 {
		t.Fatalf("results = %+v, want 2 skipped_ambiguous_tab results", got.Results)
	}
	for _, r := range got.Results {
		if r.Action != "skipped_ambiguous_tab" {
			t.Fatalf("result %+v: action = %q, want skipped_ambiguous_tab", r, r.Action)
		}
		if !strings.Contains(r.Detail, "acme/widgets#10") || !strings.Contains(r.Detail, "acme/widgets#11") {
			t.Fatalf("result %+v: detail = %q, want both PRs listed", r, r.Detail)
		}
	}
}

func TestHelperPrsyncProcess(t *testing.T) {
	if os.Getenv("PRSYNC_TEST_HELPER") != "1" {
		return
	}
	rawArgs := os.Getenv("PRSYNC_TEST_HELPER_ARGS")
	var args []string
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		t.Fatalf("decode helper args: %v", err)
	}
	var stdinBytes []byte
	if path := os.Getenv("PRSYNC_TEST_HELPER_STDIN_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read stdin file: %v", err)
		}
		stdinBytes = data
	}
	if len(stdinBytes) > 0 {
		restore := swapStdin(t, string(stdinBytes))
		defer restore()
	}
	code := Execute(context.Background(), args, os.Stdout, os.Stderr, executor.NewBasicExecutor())
	os.Exit(code)
}

func TestDispatchTwoOSProcessesSamePROneDispatches(t *testing.T) {
	home := t.TempDir()
	ghBin, _ := fixtureBins(t)
	stateDir := t.TempDir()
	promptStarted := filepath.Join(stateDir, "prompt.started")
	promptRelease := filepath.Join(stateDir, "prompt.release")
	promptLog := filepath.Join(stateDir, "prompt.log")

	herdrBin := filepath.Join(t.TempDir(), "herdr-blocking.sh")
	writeExec(t, herdrBin, fmt.Sprintf(`#!/bin/sh
set -eu
case "${1-}" in
  --version) printf 'herdr 0.8.1\n'; exit 0 ;;
esac
case "${1-} ${2-}" in
  "tab list")
    printf '{"result":{"tabs":[{"tab_id":"w2:tC","workspace_id":"w2","label":"PROJ-123","agent_status":"idle","pane_count":1}]}}\n'
    ;;
  "agent list")
    printf '{"result":{"agents":[{"pane_id":"w2:pC","tab_id":"w2:tC","agent":"codex","agent_status":"idle","state_change_seq":1,"revision":1}]}}\n'
    ;;
  "agent prompt")
    printf '%%s %%s %%s\n' "${1-}" "${2-}" "${3-}" >> %q
    touch %q
    while [ ! -f %q ]; do
      sleep 0.01
    done
    printf '{"result":{"agent":{"pane_id":"w2:pC","agent_status":"idle"}}}\n'
    ;;
  *)
    printf 'unexpected herdr args: %%s\n' "$*" >&2
    exit 1
    ;;
esac
`, promptLog, promptStarted, promptRelease))

	cfgPath := writeScanConfig(t, strings.Join([]string{
		"gh_bin=" + ghBin,
		"herdr_bin=" + herdrBin,
		"author=alice",
		"repos=acme/widgets",
		"gate_poll_ms=1",
		"dispatch_timeout_ms=10000",
		"state_file=" + filepath.Join(stateDir, "state.json"),
	}, "\n")+"\n")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runSubproc := func(args []string, stdinFile string) *exec.Cmd {
		argsJSON, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestHelperPrsyncProcess$") //nolint:gosec // re-exec test binary
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"XDG_STATE_HOME="+filepath.Join(stateDir, "xdg"),
			"PRSYNC_TEST_HELPER=1",
			"PRSYNC_TEST_HELPER_ARGS="+string(argsJSON),
			"PRSYNC_TEST_HELPER_STDIN_FILE="+stdinFile,
		)
		return cmd
	}

	// Process 1: prsync loop (1 round) holds the PR in flight inside agent prompt.
	cmd1 := runSubproc([]string{"loop", "--config", cfgPath, "--max-rounds", "1"}, "")
	var out1, err1 bytes.Buffer
	cmd1.Stdout = &out1
	cmd1.Stderr = &err1
	if err := cmd1.Start(); err != nil {
		t.Fatalf("start loop subprocess: %v", err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(promptRelease, nil, 0o600)
		_ = cmd1.Wait()
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(promptStarted); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("loop subprocess never reached prompt; stderr=%q stdout=%q", err1.String(), out1.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Process 2: one-off dispatch --go for the same PR while loop is in flight.
	stdinFile := filepath.Join(stateDir, "scan.json")
	writeFile(t, stdinFile, string(mustScanJSON(t, stdinEligibleDoc())))
	cmd2 := runSubproc([]string{"dispatch", "--go", "--stdin", "--config", cfgPath}, stdinFile)
	var out2, err2 bytes.Buffer
	cmd2.Stdout = &out2
	cmd2.Stderr = &err2
	if err := cmd2.Run(); err != nil {
		t.Fatalf("second dispatch subprocess failed: %v, stderr=%q stdout=%q", err, err2.String(), out2.String())
	}
	got2 := decodeDispatch(t, out2.Bytes())
	if len(got2.Results) != 1 || got2.Results[0].Action != "skipped_in_flight" {
		t.Fatalf("second dispatch results = %+v, want skipped_in_flight", got2.Results)
	}
	if !strings.Contains(got2.Results[0].Detail, "loop") || !strings.Contains(got2.Results[0].Detail, "since ") {
		t.Fatalf("second detail = %q, want loop holder and since timestamp", got2.Results[0].Detail)
	}

	// Release Process 1 and verify only 1 prompt was sent total.
	writeFile(t, promptRelease, "go\n")
	if err := cmd1.Wait(); err != nil {
		t.Fatalf("loop subprocess exited with %v, stderr=%q stdout=%q", err, err1.String(), out1.String())
	}
	logBytes, err := os.ReadFile(promptLog)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(strings.TrimSpace(string(logBytes)), "\n") + 1; lines != 1 {
		t.Fatalf("prompt count = %d, want 1; log=%q", lines, string(logBytes))
	}
}

func TestDispatchCatchupWhenCLIFixturesAndLedger(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, herdrBin := fixtureBins(t)
	agentListPath := filepath.Join(t.TempDir(), "agents.json")
	writeFile(t, agentListPath, `{"result":{"agents":[`+
		`{"pane_id":"w2:p1","tab_id":"w2:t1","agent":"codex","agent_status":"idle","state_change_seq":1,"revision":1},`+
		`{"pane_id":"w2:p2","tab_id":"w2:t2","agent":"codex","agent_status":"idle","state_change_seq":1,"revision":1},`+
		`{"pane_id":"w2:p3","tab_id":"w2:t3","agent":"codex","agent_status":"idle","state_change_seq":1,"revision":1},`+
		`{"pane_id":"w2:p4","tab_id":"w2:t4","agent":"codex","agent_status":"idle","state_change_seq":1,"revision":1}`+
		`]}}`)
	t.Setenv("HERDR_FAKE_AGENT_LIST", agentListPath)

	makePR := func(num int, id, mergeState, reviewDecision string, unaddressed bool) scan.PR {
		pane := fmt.Sprintf("w2:p%d", num)
		pr := scan.PR{
			Repo:             "acme/widgets",
			Number:           num,
			Title:            fmt.Sprintf("[%s] PR %d", id, num),
			URL:              fmt.Sprintf("https://github.com/acme/widgets/pull/%d", num),
			State:            "open",
			Base:             "main",
			Head:             fmt.Sprintf("fix-%d", num),
			HeadSHA:          fmt.Sprintf("sha-%d", num),
			MergeStateStatus: mergeState,
			Mergeable:        "MERGEABLE",
			ReviewDecision:   reviewDecision,
			Unaddressed:      unaddressed,
			Tab: &scan.Tab{
				TabID: fmt.Sprintf("w2:t%d", num), PaneID: &pane, WorkspaceID: "w2",
				Label: id, AgentStatus: "idle",
			},
		}
		if mergeState == "DIRTY" {
			pr.Mergeable = "CONFLICTING"
		}
		if unaddressed {
			pr.BlockingComments = []scan.Comment{{
				ThreadID:  fmt.Sprintf("PRRT_%d", num),
				CommentID: fmt.Sprintf("PRRC_%d", num),
				Author:    "reviewer",
				Path:      "a.go",
				URL:       pr.URL + "#r1",
				Body:      "fix nit",
			}}
		}
		return pr
	}

	doc := scan.Document{
		GeneratedAt: "2026-01-01T09:00:00Z",
		Author:      "alice",
		Repos:       []string{"acme/widgets"},
		PRs: []scan.PR{
			makePR(1, "PROJ-1", "BEHIND", "APPROVED", false),
			makePR(2, "PROJ-2", "BEHIND", "REVIEW_REQUIRED", true),
			makePR(3, "PROJ-3", "DIRTY", "APPROVED", false),
			makePR(4, "PROJ-4", "CLEAN", "APPROVED", false),
		},
		InaccessibleRepos: []string{},
		Warnings:          []string{},
	}

	for _, tc := range []struct {
		when        string
		wantActions map[string]string // "number:kind" -> action
	}{
		{
			when: "never",
			wantActions: map[string]string{
				"1:comment": dispatch.ActionSkippedAddressed,
				"2:comment": dispatch.ActionDispatched,
				"3:comment": dispatch.ActionSkippedAddressed,
				"4:comment": dispatch.ActionSkippedAddressed,
			},
		},
		{
			when: "approved",
			wantActions: map[string]string{
				"1:merge":   dispatch.ActionDispatched,
				"2:comment": dispatch.ActionDispatched,
				"3:merge":   dispatch.ActionDispatched,
				"4:comment": dispatch.ActionSkippedAddressed,
			},
		},
		{
			when: "approved_or_threads",
			wantActions: map[string]string{
				"1:merge":   dispatch.ActionDispatched,
				"2:comment": dispatch.ActionDispatched,
				"2:merge":   dispatch.ActionDispatched,
				"3:merge":   dispatch.ActionDispatched,
				"4:comment": dispatch.ActionSkippedAddressed,
			},
		},
		{
			when: "conflicts",
			wantActions: map[string]string{
				"1:comment": dispatch.ActionSkippedAddressed,
				"2:comment": dispatch.ActionDispatched,
				"3:merge":   dispatch.ActionDispatched,
				"4:comment": dispatch.ActionSkippedAddressed,
			},
		},
	} {
		t.Run(tc.when, func(t *testing.T) {
			stateDir := t.TempDir()
			statePath := filepath.Join(stateDir, "state.json")
			cfgPath := writeScanConfig(t, strings.Join([]string{
				"herdr_bin=" + herdrBin,
				"author=alice",
				"gate_poll_ms=1",
				"dispatch_catchup=merge",
				"dispatch_catchup_when=" + tc.when,
				"state_file=" + statePath,
			}, "\n")+"\n")

			restore := swapStdin(t, string(mustScanJSON(t, doc)))
			defer restore()

			var stdout, stderr bytes.Buffer
			code := Execute(context.Background(), []string{"dispatch", "--go", "--stdin", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
			if code != ExitOK {
				t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
			}
			got := decodeDispatch(t, stdout.Bytes())
			if len(got.Results) != len(tc.wantActions) {
				t.Fatalf("results len = %d, want %d: %+v", len(got.Results), len(tc.wantActions), got.Results)
			}
			gotMap := make(map[string]string, len(got.Results))
			for _, r := range got.Results {
				gotMap[fmt.Sprintf("%d:%s", r.Number, r.Kind)] = r.Action
				if r.Number == 3 && r.Kind == dispatch.KindMerge && !strings.Contains(r.RenderedPrompt, "Resolve any conflicts") {
					t.Fatalf("DIRTY prompt missing conflict resolution: %q", r.RenderedPrompt)
				}
			}
			for k, wantAction := range tc.wantActions {
				if gotMap[k] != wantAction {
					t.Fatalf("result %s = %q, want %q (all=%+v)", k, gotMap[k], wantAction, got.Results)
				}
			}

			lgr := &ledger.Store{Path: filepath.Join(stateDir, "ledger.jsonl")}
			entries, err := lgr.Load()
			if err != nil {
				t.Fatalf("load ledger: %v", err)
			}
			wantLedgerCount := 0
			for _, a := range tc.wantActions {
				if a == dispatch.ActionDispatched {
					wantLedgerCount++
				}
			}
			if len(entries) != wantLedgerCount {
				t.Fatalf("ledger entries = %d (%+v), want %d", len(entries), entries, wantLedgerCount)
			}
		})
	}
}

func stdinEligibleDoc() scan.Document {
	line := 42
	id := "PROJ-123"
	pane := "w2:pC"
	return scan.Document{
		GeneratedAt: "2026-01-01T09:00:00Z",
		Author:      "alice",
		Repos:       []string{"acme/widgets"},
		PRs: []scan.PR{{
			Repo:        "acme/widgets",
			Number:      123,
			Title:       "[PROJ-123] Fix the widget",
			URL:         "https://github.com/acme/widgets/pull/123",
			Identifier:  &id,
			Unaddressed: true,
			BlockingComments: []scan.Comment{{
				ThreadID:  "PRRT_widget",
				CommentID: "PRRC_widget",
				Author:    "reviewer-login",
				Path:      "src/widget.go",
				Line:      &line,
				URL:       "https://github.com/acme/widgets/pull/123#discussion_r1",
				Body:      "This should handle the nil case.",
			}},
			Tab: &scan.Tab{
				TabID: "w2:tC", PaneID: &pane, WorkspaceID: "w2",
				Label: "PROJ-123", AgentStatus: "idle",
			},
		}},
		InaccessibleRepos: []string{},
		Warnings:          []string{},
	}
}

func mustScanJSON(t *testing.T, doc scan.Document) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func decodeDispatch(t *testing.T, raw []byte) dispatch.Document {
	t.Helper()
	var got dispatch.Document
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json: %v\n%s", err, raw)
	}
	return got
}

func swapStdin(t *testing.T, body string) (restore func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	done := make(chan struct{})
	go func() {
		_, _ = io.WriteString(w, body)
		_ = w.Close()
		close(done)
	}()
	return func() {
		<-done
		os.Stdin = old
		_ = r.Close()
	}
}
