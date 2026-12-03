package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInboundFileSameCleanPathUsesPlatformCanonicalComparison(t *testing.T) {
	if !sameCleanPath(`\\?\C:\Users\Codex\Downloads\spec.pdf`, `c:/users/codex/downloads/spec.pdf`) {
		t.Fatal("expected Windows-like inbound file paths to compare by canonical identity")
	}
	if sameCleanPath("", `c:/users/codex/downloads/spec.pdf`) {
		t.Fatal("did not expect empty inbound file path to match a real path")
	}
}

// The copy fallback runs when the staging dir and the workspace live on
// different volumes. On Windows the source cannot be removed while its handle
// is still open, so the move must close it first.
func TestCopyFileThenRemoveSourceMovesFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "spec.pdf")
	dst := filepath.Join(t.TempDir(), "spec.pdf")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	if err := copyFileThenRemoveSource(src, dst); err != nil {
		t.Fatalf("copyFileThenRemoveSource: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("destination content = %q, want %q", got, "payload")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("expected source to be removed, stat err = %v", err)
	}
}

// A directory opens fine but cannot be read as a file, so the copy fails after
// the destination has been created.
func TestCopyFileThenRemoveSourceRemovesPartialDestinationOnCopyFailure(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "spec.pdf")

	if err := copyFileThenRemoveSource(src, dst); err == nil {
		t.Fatal("expected error when the source cannot be read")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("expected no partial destination left behind, stat err = %v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("expected source to survive a failed copy, stat err = %v", err)
	}
}

func TestCopyFileThenRemoveSourceKeepsExistingDestinationWhenSourceMissing(t *testing.T) {
	src := filepath.Join(t.TempDir(), "missing.pdf")
	dst := filepath.Join(t.TempDir(), "spec.pdf")
	if err := os.WriteFile(dst, []byte("earlier"), 0o600); err != nil {
		t.Fatalf("write existing destination: %v", err)
	}

	if err := copyFileThenRemoveSource(src, dst); err == nil {
		t.Fatal("expected error for missing source")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("expected existing destination to survive, read err = %v", err)
	}
	if string(got) != "earlier" {
		t.Fatalf("existing destination content = %q, want %q", got, "earlier")
	}
}

// Holding the source open blocks its removal on Windows; the delivered copy
// must still count as success there (and trivially does elsewhere).
func TestCopyFileThenRemoveSourceKeepsDestinationWhenSourceRemovalFails(t *testing.T) {
	src := filepath.Join(t.TempDir(), "spec.pdf")
	dst := filepath.Join(t.TempDir(), "spec.pdf")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	held, err := os.Open(src)
	if err != nil {
		t.Fatalf("hold source open: %v", err)
	}
	defer held.Close()

	if err := copyFileThenRemoveSource(src, dst); err != nil {
		t.Fatalf("copyFileThenRemoveSource: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("destination content = %q, want %q", got, "payload")
	}
}

func TestSanitizeInboundWorkspaceFileNameReplacesWindowsIllegalCharacters(t *testing.T) {
	cases := map[string]string{
		`what?.txt`:       "what-.txt",
		`a*b"c<d>e|f.txt`: "a-b-c-d-e-f.txt",
		"tab\tname.txt":   "tab-name.txt",
		"plain name.txt":  "plain name.txt",
	}
	for name, want := range cases {
		if got := sanitizeInboundWorkspaceFileName(name); got != want {
			t.Errorf("sanitizeInboundWorkspaceFileName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSanitizeInboundWorkspaceFileNameEscapesWindowsDeviceNames(t *testing.T) {
	cases := map[string]string{
		"nul":         "_nul",
		"CON":         "_CON",
		"aux.txt":     "_aux.txt",
		"com1":        "_com1",
		"LPT9.log":    "_LPT9.log",
		"com0":        "com0",
		"console.txt": "console.txt",
		"null.txt":    "null.txt",
		"spec.pdf":    "spec.pdf",
		"":            "attachment.bin",
	}
	for name, want := range cases {
		if got := sanitizeInboundWorkspaceFileName(name); got != want {
			t.Errorf("sanitizeInboundWorkspaceFileName(%q) = %q, want %q", name, got, want)
		}
	}
}
