package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeUIFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUIFileOnAskAndReply(t *testing.T) {
	useState(t)
	good := writeUIFile(t, `{"components": [
  {"id": "root", "component": "Column", "children": ["h", "c"]},
  {"id": "h", "component": "Text", "text": "Disk alert"},
  {"id": "c", "component": "Text", "text": "node-7 at 91%", "variant": "caption"}
]}`)
	stdout, stderr, code := runCLI("ask", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", good, "Disk alert on node-7?")
	if code != 0 {
		t.Fatalf("ask --ui-file = %d\n%s", code, stderr)
	}
	id := strings.TrimSpace(stdout)
	got := showJSON(t, id)
	if !strings.Contains(string(got.UI), `"Disk alert"`) || !strings.Contains(string(got.Messages[0].UI), `"Disk alert"`) {
		t.Fatalf("stored ui = %s / %s", got.UI, got.Messages[0].UI)
	}

	reply := writeUIFile(t, `{"components": [{"id": "root", "component": "Text", "text": "Rotated"}]}`)
	if _, stderr, code := runCLI("reply", id, "--ui-file", reply, "Rotated the logs."); code != 0 {
		t.Fatalf("reply --ui-file = %d\n%s", code, stderr)
	}
	msgs := showJSON(t, id).Messages
	if !strings.Contains(string(msgs[len(msgs)-1].UI), `"Rotated"`) {
		t.Fatalf("reply ui = %s", msgs[len(msgs)-1].UI)
	}
}

func TestUIFileRejectsBadBodiesLoudly(t *testing.T) {
	useState(t)
	bad := writeUIFile(t, `{"components": [{"id": "root", "component": "Button", "child": "x"}]}`)
	_, stderr, code := runCLI("ask", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", bad, "Disk alert on node-7?")
	if code != 2 || !strings.Contains(stderr, `unknown component "Button"`) || !strings.Contains(stderr, "want one of Text") {
		t.Fatalf("ask with bad ui = %d\n%s", code, stderr)
	}
	assertNoItems(t)

	_, stderr, code = runCLI("ask", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", filepath.Join(t.TempDir(), "missing.json"), "Disk alert on node-7?")
	if code != 2 || !strings.Contains(stderr, "decide ui file") {
		t.Fatalf("ask with missing ui file = %d\n%s", code, stderr)
	}
}
