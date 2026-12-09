package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/decide"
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
	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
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
	_, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", bad, "Disk alert on node-7?")
	if code != 2 || !strings.Contains(stderr, `unknown component "Button"`) || !strings.Contains(stderr, "want one of Text") {
		t.Fatalf("ask with bad ui = %d\n%s", code, stderr)
	}
	assertNoItems(t)

	_, stderr, code = runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", filepath.Join(t.TempDir(), "missing.json"), "Disk alert on node-7?")
	if code != 2 || !strings.Contains(stderr, "decide ui file") {
		t.Fatalf("ask with missing ui file = %d\n%s", code, stderr)
	}
}

func TestShowSummarizesAnsweredInputValues(t *testing.T) {
	useState(t)
	body := writeUIFile(t, `{"components": [{"id": "root", "component": "CheckBox", "label": "Skip optibot", "value": false}]}`)
	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--ui-file", body, "Enqueue now?")
	if code != 0 {
		t.Fatalf("ask = %d\n%s", code, stderr)
	}
	id := strings.TrimSpace(stdout)
	led, err := decide.Open(filepath.Join(os.Getenv("XDG_STATE_HOME"), "decide"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.AnswerValuesAt(id, "a", decide.ViaUI, json.RawMessage(`{"root": true}`), time.Time{}); err != nil {
		t.Fatal(err)
	}
	out, _, _ := runCLI("show", id)
	if !strings.Contains(out, "answer: a: Alpha\n  Skip optibot: yes\n") {
		t.Fatalf("show text =\n%s", out)
	}
	if got := showJSON(t, id); !strings.Contains(string(got.Answer.Values), `"root"`) {
		t.Fatalf("show --json answer.values = %s", got.Answer.Values)
	}
}

func TestAttachOnAskAndReply(t *testing.T) {
	useState(t)
	dir := t.TempDir()
	shot := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(shot, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...), 0o600); err != nil {
		t.Fatal(err)
	}
	body := writeUIFile(t, `{"components": [{"id": "root", "component": "Image", "url": "attachment:shot.png", "description": "login page"}]}`)
	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a",
		"--attach", shot, "--ui-file", body, "Is this the login bug?")
	if code != 0 {
		t.Fatalf("ask --attach = %d\n%s", code, stderr)
	}
	id := strings.TrimSpace(stdout)
	got := showJSON(t, id)
	if len(got.Attachments) != 1 || got.Attachments[0].Name != "shot.png" || got.Attachments[0].Type != "image/png" {
		t.Fatalf("attachments = %+v", got.Attachments)
	}
	out, _, _ := runCLI("show", id)
	if !strings.Contains(out, "attachment: shot.png (image/png, 40 bytes) ") {
		t.Fatalf("show text =\n%s", out)
	}
	if _, stderr, code := runCLI("reply", id, "--attach", shot, "Same page after the fix."); code != 0 {
		t.Fatalf("reply --attach = %d\n%s", code, stderr)
	}
	if msgs := showJSON(t, id).Messages; len(msgs[len(msgs)-1].Attachments) != 1 {
		t.Fatalf("reply attachments = %+v", msgs[len(msgs)-1].Attachments)
	}

	gif := filepath.Join(dir, "x.gif")
	_ = os.WriteFile(gif, []byte("GIF89a......"), 0o600)
	for name, args := range map[string][]string{
		"gif":     {"--attach", gif},
		"missing": {"--attach", filepath.Join(dir, "nope.png")},
		"unref":   {"--ui-file", body},
	} {
		_, stderr, code := runCLI(append([]string{"reply", id}, append(args, "x")...)...)
		if code != 2 || !strings.Contains(stderr, "attach") {
			t.Errorf("%s: reply = %d\n%s", name, code, stderr)
		}
	}
}

func TestEditUpdatesTheLatestAgentMessageInPlace(t *testing.T) {
	useState(t)
	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a", "Roll out the fix?")
	if code != 0 {
		t.Fatalf("ask = %d\n%s", code, stderr)
	}
	id := strings.TrimSpace(stdout)
	card := writeUIFile(t, `{"components": [{"id": "root", "component": "Text", "text": "Deploy 10%"}]}`)
	if _, stderr, code := runCLI("reply", id, "--ui-file", card, "Deploy 10% done."); code != 0 {
		t.Fatalf("reply = %d\n%s", code, stderr)
	}
	n := len(showJSON(t, id).Messages)
	next := writeUIFile(t, `{"components": [{"id": "root", "component": "Text", "text": "Deploy 60%"}]}`)
	if _, stderr, code := runCLI("edit", id, "--ui-file", next, "Deploy 60% done."); code != 0 {
		t.Fatalf("edit = %d\n%s", code, stderr)
	}
	if _, stderr, code := runCLI("edit", id, "--ui-file", next); code != 0 {
		t.Fatalf("edit with only a body = %d\n%s", code, stderr)
	}
	got := showJSON(t, id)
	last := got.Messages[len(got.Messages)-1]
	if len(got.Messages) != n || last.Text != "Deploy 60% done." || !strings.Contains(string(last.UI), "60%") || last.UpdatedAt == nil || len(last.Revisions) != 2 {
		t.Fatalf("after edit: %d messages, last %+v", len(got.Messages), last)
	}
	for name, args := range map[string][]string{
		"nothing":  {"edit", id},
		"no id":    {"edit"},
		"bad body": {"edit", id, "--ui-file", writeUIFile(t, `{"components": [{"id": "root", "component": "Button"}]}`)},
	} {
		if _, stderr, code := runCLI(args...); code != 2 {
			t.Errorf("%s: code = %d, want 2\n%s", name, code, stderr)
		}
	}
}

// An agent reads an attached image with its file tools, so show names the
// stored file for the question and for every message.
func TestShowGivesAttachmentPaths(t *testing.T) {
	useState(t)
	shot := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(shot, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ada", "--kind", "relay", "--option", "a:Alpha", "--option", "b:Beta", "--rec", "a", "--attach", shot, "Is this the login bug?")
	if code != 0 {
		t.Fatalf("ask --attach = %d\n%s", code, stderr)
	}
	id := strings.TrimSpace(stdout)
	if _, stderr, code := runCLI("reply", id, "--attach", shot, "Same page after the fix."); code != 0 {
		t.Fatalf("reply --attach = %d\n%s", code, stderr)
	}
	got := showJSON(t, id)
	path := got.Attachments[0].Path
	if !filepath.IsAbs(path) || !strings.HasSuffix(path, got.Attachments[0].SHA256+".png") {
		t.Fatalf("show --json attachment path = %q", path)
	}
	if b, err := os.ReadFile(path); err != nil || len(b) != 40 {
		t.Fatalf("read %s: %d bytes, %v", path, len(b), err)
	}
	if msgs := got.Messages; msgs[len(msgs)-1].Attachments[0].Path != path {
		t.Fatalf("message attachment = %+v", msgs[len(msgs)-1].Attachments)
	}
	out, _, _ := runCLI("show", id)
	line := "attachment: shot.png (image/png, 40 bytes) " + path + "\n"
	// Once replied to, the ask is also the thread's first message.
	if strings.Count(out, line) != 3 || !strings.HasSuffix(out, "Same page after the fix.\n"+line) {
		t.Fatalf("show text wants %q for the ask, its message and the reply:\n%s", line, out)
	}
}
