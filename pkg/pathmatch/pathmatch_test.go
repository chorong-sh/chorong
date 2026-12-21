package pathmatch_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chorong-sh/chorong/pkg/pathmatch"
)

func TestCanonical(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(realDir, "repo", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(realDir, "link-repo")
	if err := os.Symlink(filepath.Join(realDir, "repo"), link); err != nil {
		t.Fatal(err)
	}

	got, err := pathmatch.Canonical(filepath.Join(link, "sub"))
	if err != nil {
		t.Fatalf("Canonical(symlink/sub): %v", err)
	}
	if got != sub {
		t.Fatalf("Canonical(symlink/sub) = %q, want %q", got, sub)
	}

	// Nonexistent subdirectory beneath an existing symlink resolves through the symlink.
	missing := filepath.Join(link, "deleted-wt", "nested")
	wantMissing := filepath.Join(realDir, "repo", "deleted-wt", "nested")
	got, err = pathmatch.Canonical(missing)
	if err != nil {
		t.Fatalf("Canonical(missing): %v", err)
	}
	if got != wantMissing {
		t.Fatalf("Canonical(missing) = %q, want %q", got, wantMissing)
	}

	// Empty path is an error.
	if _, err := pathmatch.Canonical(""); err == nil {
		t.Fatal("Canonical(\"\") succeeded, want error")
	}

	// Symlink loop is a non-ENOENT error.
	loopA := filepath.Join(realDir, "loop-a")
	loopB := filepath.Join(realDir, "loop-b")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}
	if _, err := pathmatch.Canonical(loopA); err == nil {
		t.Fatal("Canonical(loop) succeeded, want error")
	}
}

func TestCovers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		root   string
		target string
		want   bool
	}{
		{name: "exact match", root: "/a/b", target: "/a/b", want: true},
		{name: "direct child", root: "/a/b", target: "/a/b/c", want: true},
		{name: "nested child", root: "/a/b", target: "/a/b/c/d", want: true},
		{name: "child starting with dotdot", root: "/a/b", target: "/a/b/..c", want: true},
		{name: "sibling with shared prefix", root: "/a/b", target: "/a/bc", want: false},
		{name: "sibling with hyphen", root: "/a/b", target: "/a/b-wt-1", want: false},
		{name: "parent", root: "/a/b", target: "/a", want: false},
		{name: "unrelated", root: "/a/b", target: "/x/y", want: false},
		{name: "root covers child", root: "/", target: "/a/b", want: true},
		{name: "root covers root", root: "/", target: "/", want: true},
		{name: "empty root", root: "", target: "/a/b", want: false},
		{name: "empty target", root: "/a/b", target: "", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pathmatch.Covers(tc.root, tc.target); got != tc.want {
				t.Errorf("Covers(%q, %q) = %v, want %v", tc.root, tc.target, got, tc.want)
			}
		})
	}
}
