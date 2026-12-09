package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/chorong-sh/chorong/decide"
)

// rejectLongLinesFlag returns a usage error when --long-lines is passed.
func rejectLongLinesFlag(args []string) error {
	for _, a := range args {
		if a == "--" {
			return nil
		}
		if a == "--long-lines" || a == "-long-lines" || strings.HasPrefix(a, "--long-lines=") || strings.HasPrefix(a, "-long-lines=") {
			return fmt.Errorf(`--long-lines was removed; no flag skips inbox shape checks
A person reads this in an inbox, often at a glance. Expected shape:
  - First line: the verdict (max 100 chars), readable alone, followed by a blank line or bullet.
  - Details as short bullet lines (no paragraph over 3 lines, max 160 chars per line, max 1200 chars total).
  - Pass multi-line text through --text-file or stdin, and exact post drafts or forwarded user text through --verbatim-file`)
		}
	}
	return nil
}

// resolveVerbatim returns the verbatim draft from --verbatim or --verbatim-file.
// The file is read byte for byte. Passing both is a usage error.
// readUIFile reads an A2UI rich body, flattens one written as a tree (see
// decide.FlattenUI) and checks it (see decide.ValidateUI).
// No path means no body.
func readUIFile(path string) (json.RawMessage, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path) //nolint:gosec // G304: user-specified body file path
	if err != nil {
		return nil, fmt.Errorf("decide ui file: %w", err)
	}
	if raw, err = decide.FlattenUI(raw); err != nil {
		return nil, err
	}
	if err := decide.ValidateUI(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func resolveVerbatim(verbatim, verbatimFile string) (string, error) {
	if verbatim != "" && verbatimFile != "" {
		return "", fmt.Errorf("decide verbatim comes from --verbatim or --verbatim-file, not both")
	}
	if verbatimFile == "" {
		return verbatim, nil
	}
	raw, err := os.ReadFile(verbatimFile) //nolint:gosec // G304: user-specified draft file path
	if err != nil {
		return "", fmt.Errorf("decide verbatim file: %w", err)
	}
	return string(raw), nil
}

// storeAttachFiles stores each --attach file under its base name and
// checks them against the body's attachment: images.
func storeAttachFiles(paths []string, ui json.RawMessage) ([]decide.Attachment, error) {
	if len(paths) == 0 {
		return nil, decide.CheckUIAttachments(ui, nil) //nolint:wrapcheck // names the problem
	}
	led, err := openLedger()
	if err != nil {
		return nil, err
	}
	atts := make([]decide.Attachment, 0, len(paths))
	for _, p := range paths {
		data, err := readBounded(p, decide.MaxAttachmentBytes)
		if err != nil {
			return nil, fmt.Errorf("decide attach %s: %w", p, err)
		}
		a, err := led.StoreAttachment(filepath.Base(p), data)
		if err != nil {
			return nil, err //nolint:wrapcheck // names the file and the problem
		}
		atts = append(atts, a)
	}
	return atts, decide.CheckUIAttachments(ui, atts) //nolint:wrapcheck // names the problem
}

// readBounded reads path, refusing more than limit bytes.
func readBounded(path string, limit int) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: user-specified attachment path
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the file
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the file
	}
	if len(data) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}
