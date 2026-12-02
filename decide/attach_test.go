package decide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Minimal bodies that http.DetectContentType names by their signatures.
var (
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	jpegBytes = append([]byte("\xff\xd8\xff\xe0"), make([]byte, 32)...)
	webpBytes = append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), make([]byte, 32)...)
)

func TestStoreAttachmentKeepsImagesByContent(t *testing.T) {
	led := inboxLedger(t)
	for name, tc := range map[string]struct {
		data []byte
		typ  string
	}{"shot.png": {pngBytes, "image/png"}, "photo.JPG": {jpegBytes, "image/jpeg"}, "a-b_c.1.webp": {webpBytes, "image/webp"}} {
		a, err := led.StoreAttachment(name, tc.data)
		if err != nil {
			t.Fatalf("StoreAttachment(%s) = %v", name, err)
		}
		if a.Name != name || a.Type != tc.typ || a.Size != int64(len(tc.data)) || len(a.SHA256) != 64 {
			t.Fatalf("attachment = %+v", a)
		}
		path, typ, err := led.AttachmentFile(a.SHA256)
		if err != nil || typ != tc.typ {
			t.Fatalf("AttachmentFile = %q %q %v", path, typ, err)
		}
		got, _ := os.ReadFile(path)
		if !bytes.Equal(got, tc.data) {
			t.Fatalf("stored bytes differ for %s", name)
		}
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
		}
	}
	again, err := led.StoreAttachment("copy.png", pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(led.dir, "attachments", again.SHA256+".*"))
	if len(files) != 1 {
		t.Fatalf("same bytes stored as %d files, want 1", len(files))
	}
}

func TestStoreAttachmentRefusesWhatIsNotASmallImage(t *testing.T) {
	led := inboxLedger(t)
	cases := map[string]struct {
		name string
		data []byte
		want []string
	}{
		"gif":         {"a.gif", []byte("GIF89a......"), []string{"image/gif", "png, jpeg or webp"}},
		"svg":         {"a.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), []string{"png, jpeg or webp"}},
		"html":        {"a.png", []byte("<html><script>alert(1)</script></html>"), []string{"text/html", "png, jpeg or webp"}},
		"empty":       {"a.png", nil, []string{"empty"}},
		"too big":     {"a.png", append(append([]byte{}, pngBytes...), make([]byte, MaxAttachmentBytes)...), []string{"bytes", fmt.Sprint(MaxAttachmentBytes)}},
		"path":        {"../a.png", pngBytes, []string{`"../a.png"`, "name"}},
		"dir":         {"x/a.png", pngBytes, []string{"name"}},
		"hidden":      {".a.png", pngBytes, []string{"name"}},
		"space":       {"a b.png", pngBytes, []string{"name"}},
		"no name":     {"", pngBytes, []string{"name"}},
		"long name":   {strings.Repeat("a", 101) + ".png", pngBytes, []string{"name"}},
		"colon":       {"attachment:a.png", pngBytes, []string{"name"}},
		"nul in name": {"a\x00.png", pngBytes, []string{"name"}},
	}
	for label, tc := range cases {
		_, err := led.StoreAttachment(tc.name, tc.data)
		if err == nil {
			t.Errorf("%s: StoreAttachment = nil, want an error", label)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", label, err, w)
			}
		}
	}
	if files, _ := filepath.Glob(filepath.Join(led.dir, "attachments", "*")); len(files) != 0 {
		t.Fatalf("refused attachments left files: %v", files)
	}
	for _, sha := range []string{"", "abc", "../../etc/passwd", strings.Repeat("g", 64), strings.Repeat("a", 64)} {
		if _, _, err := led.AttachmentFile(sha); err == nil {
			t.Errorf("AttachmentFile(%q) = nil, want an error", sha)
		}
	}
}

func TestAttachmentsOnAsksAndReplies(t *testing.T) {
	led := inboxLedger(t)
	shot, err := led.StoreAttachment("shot.png", pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	ui := json.RawMessage(`{"components": [{"id": "root", "component": "Image", "url": "attachment:shot.png", "description": "the bug"}]}`)
	it, err := led.Create(&Item{
		Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Is this the bug?", Options: yesNo,
		UI: ui, Attachments: []Attachment{shot},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := led.Get(it.ID)
	if len(got.Attachments) != 1 || len(got.Messages[0].Attachments) != 1 || got.Messages[0].Attachments[0] != shot {
		t.Fatalf("attachments = %+v / %+v", got.Attachments, got.Messages[0].Attachments)
	}
	rep, err := led.ReplyAttach(it.ID, "", "Two more.", "", nil, []Attachment{shot, {Name: "b.png", Type: shot.Type, Size: shot.Size, SHA256: shot.SHA256}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if last := rep.Messages[len(rep.Messages)-1]; len(last.Attachments) != 2 {
		t.Fatalf("reply attachments = %+v", last.Attachments)
	}

	bad := map[string]struct {
		ui   string
		atts []Attachment
		want []string
	}{
		"missing ref":  {`{"components": [{"id": "root", "component": "Image", "url": "attachment:other.png"}]}`, []Attachment{shot}, []string{`"other.png"`, "not attached", "shot.png"}},
		"duplicate":    {"", []Attachment{shot, shot}, []string{"duplicate", `"shot.png"`}},
		"too many":     {"", manyAttachments(shot, MaxAttachments+1), []string{fmt.Sprint(MaxAttachments)}},
		"not stored":   {"", []Attachment{{Name: "x.png", Type: "image/png", Size: 1, SHA256: strings.Repeat("a", 64)}}, []string{`"x.png"`, "not stored"}},
		"bad metadata": {"", []Attachment{{Name: "../x.png", Type: "text/html", Size: 1, SHA256: shot.SHA256}}, []string{"name"}},
	}
	for label, tc := range bad {
		if _, err := led.ReplyAttach(it.ID, "", "x", "", json.RawMessage(tc.ui), tc.atts, nil, false); err == nil {
			t.Errorf("%s: ReplyAttach = nil, want an error", label)
		} else {
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: error %q does not mention %q", label, err, w)
				}
			}
		}
	}
	if n := len(mustGet(t, led, it.ID).Messages); n != 2 {
		t.Fatalf("messages = %d after refused replies, want 2", n)
	}
	if _, err := led.ReplyAttach(it.ID, "", "x", "", ui, nil, nil, false); err == nil || !strings.Contains(err.Error(), "not attached") {
		t.Fatalf("an attachment: image with nothing attached = %v", err)
	}
}

func TestValidateUIAttachmentURLs(t *testing.T) {
	img := func(u string) json.RawMessage {
		return uiWith(fmt.Sprintf(`{"id": "root", "component": "Image", "url": %q}`, u))
	}
	if err := ValidateUI(img("attachment:shot-1.png")); err != nil {
		t.Fatalf("attachment URL = %v", err)
	}
	for _, u := range []string{"attachment:", "attachment:../x.png", "attachment:a b.png", "attachment://x.png"} {
		if err := ValidateUI(img(u)); err == nil {
			t.Errorf("ValidateUI(%q) = nil, want an error", u)
		}
	}
}

func manyAttachments(a Attachment, n int) []Attachment {
	out := make([]Attachment, n)
	for i := range out {
		out[i] = a
		out[i].Name = fmt.Sprintf("a%d.png", i)
	}
	return out
}
