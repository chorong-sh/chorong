package decide

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// An attachment is an image filed with an ask or reply (decide ask/reply
// --attach). The bytes live under the ledger's attachments/ directory,
// named by their SHA-256, and decide web serves them same-origin. Only
// png, jpeg and webp are kept, recognized by content, not by name.
const (
	MaxAttachmentBytes = 5 << 20
	MaxAttachments     = 6
	attachmentsDir     = "attachments"
	// UIAttachmentScheme prefixes an A2UI Image url that names an attachment
	// of the same message: "attachment:shot.png".
	UIAttachmentScheme = "attachment:"
)

// Attachment is one stored image as a message lists it.
type Attachment struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// Path is the stored file, filled in by decide show for an agent to
	// read; it is never stored.
	Path string `json:"path,omitempty"`
}

var (
	attachmentExt  = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
	attachmentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	attachmentSHA  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func checkAttachmentName(name string) error {
	if !attachmentName.MatchString(name) {
		return fmt.Errorf("decide attachment name %q: want 1 to 100 letters, digits, '.', '_' or '-', not starting with '.'", name)
	}
	return nil
}

// StoreAttachment keeps data as an attachment called name and returns how
// a message lists it. The same bytes are stored once.
// ponytail: files are never collected; a refused ask can leave one behind.
func (l *Ledger) StoreAttachment(name string, data []byte) (Attachment, error) {
	if err := checkAttachmentName(name); err != nil {
		return Attachment{}, err
	}
	if len(data) == 0 {
		return Attachment{}, fmt.Errorf("decide attachment %s is empty", name)
	}
	if len(data) > MaxAttachmentBytes {
		return Attachment{}, fmt.Errorf("decide attachment %s is %d bytes, want at most %d bytes", name, len(data), MaxAttachmentBytes)
	}
	typ := strings.SplitN(http.DetectContentType(data), ";", 2)[0]
	ext, ok := attachmentExt[typ]
	if !ok {
		return Attachment{}, fmt.Errorf("decide attachment %s is %s, want a png, jpeg or webp image", name, typ)
	}
	sum := sha256.Sum256(data)
	a := Attachment{Name: name, Type: typ, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	dir := filepath.Join(l.dir, attachmentsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	path := filepath.Join(dir, a.SHA256+ext)
	if _, err := os.Stat(path); err == nil {
		return a, nil
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	return a, nil
}

// AttachmentFile returns the stored file and its media type for sha.
func (l *Ledger) AttachmentFile(sha string) (string, string, error) {
	if !attachmentSHA.MatchString(sha) {
		return "", "", fmt.Errorf("decide attachment %q: want a sha256 in lowercase hex", sha)
	}
	for typ, ext := range attachmentExt {
		path := filepath.Join(l.dir, attachmentsDir, sha+ext)
		if _, err := os.Stat(path); err == nil {
			return path, typ, nil
		}
	}
	return "", "", fmt.Errorf("decide attachment %s: %w", sha, os.ErrNotExist)
}

// StoredAttachment is the attachment name for the stored image sha, as a
// message lists it.
func (l *Ledger) StoredAttachment(name, sha string) (Attachment, error) {
	if err := checkAttachmentName(name); err != nil {
		return Attachment{}, err
	}
	path, typ, err := l.AttachmentFile(sha)
	if err != nil {
		return Attachment{}, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return Attachment{}, fmt.Errorf("decide attachment: %w", err)
	}
	return Attachment{Name: name, Type: typ, Size: fi.Size(), SHA256: sha}, nil
}

// WithPaths returns atts with Path set to each stored file.
func (l *Ledger) WithPaths(atts []Attachment) []Attachment {
	out := append([]Attachment(nil), atts...)
	for i := range out {
		out[i].Path, _, _ = l.AttachmentFile(out[i].SHA256)
	}
	return out
}

// CheckUIAttachments checks a message's attachment list (count, names)
// and that every attachment: image in body ui names one of them.
func CheckUIAttachments(ui json.RawMessage, atts []Attachment) error {
	if len(atts) > MaxAttachments {
		return fmt.Errorf("decide message has %d attachments, want at most %d", len(atts), MaxAttachments)
	}
	names := map[string]bool{}
	have := make([]string, 0, len(atts))
	for _, a := range atts {
		if err := checkAttachmentName(a.Name); err != nil {
			return err
		}
		if names[a.Name] {
			return fmt.Errorf("decide attachment name %q is a duplicate", a.Name)
		}
		names[a.Name] = true
		have = append(have, a.Name)
	}
	for _, ref := range uiAttachmentRefs(ui) {
		if !names[ref] {
			return fmt.Errorf("decide ui: image %q is not attached (attached: %s); add --attach <file>", ref, strings.Join(have, ", "))
		}
	}
	return nil
}

// checkAttachments is CheckUIAttachments plus each file being stored.
func (l *Ledger) checkAttachments(ui json.RawMessage, atts []Attachment) error {
	if err := CheckUIAttachments(ui, atts); err != nil {
		return err
	}
	for _, a := range atts {
		if _, typ, err := l.AttachmentFile(a.SHA256); err != nil || typ != a.Type {
			return fmt.Errorf("decide attachment %q is not stored; attach it with --attach", a.Name)
		}
	}
	return nil
}

// uiAttachmentRefs lists the attachment names a body's images point at.
func uiAttachmentRefs(ui json.RawMessage) []string {
	var body struct {
		Components []struct {
			Component string `json:"component"`
			URL       any    `json:"url"`
		} `json:"components"`
	}
	if json.Unmarshal(ui, &body) != nil {
		return nil
	}
	var out []string
	for _, c := range body.Components {
		if u, ok := c.URL.(string); ok && c.Component == "Image" && strings.HasPrefix(u, UIAttachmentScheme) {
			out = append(out, strings.TrimPrefix(u, UIAttachmentScheme))
		}
	}
	return out
}

// checkUIImageURL accepts an absolute http(s) URL or attachment:<name>.
func checkUIImageURL(u string) error {
	if name, ok := strings.CutPrefix(u, UIAttachmentScheme); ok {
		if checkAttachmentName(name) != nil {
			return fmt.Errorf(`"url" %q names no valid attachment; want attachment:<file name>`, u)
		}
		return nil
	}
	if !httpURL(u) {
		return fmt.Errorf(`"url" must be an absolute http(s) URL or attachment:<name>, found %q`, u)
	}
	return nil
}

// WithImageLines ends text with one "[image <name>: <path>]" line per
// stored image, so an agent reading the note can open each file.
func (l *Ledger) WithImageLines(text string, atts []Attachment) string {
	for _, a := range l.WithPaths(atts) {
		text = strings.TrimSpace(text + "\n[image " + a.Name + ": " + a.Path + "]")
	}
	return text
}

// attachmentNote names images as text, for where only text fits.
func attachmentNote(atts []Attachment) string {
	parts := make([]string, len(atts))
	for i, a := range atts {
		parts[i] = "[image " + a.Name + "]"
	}
	return strings.Join(parts, " ")
}
