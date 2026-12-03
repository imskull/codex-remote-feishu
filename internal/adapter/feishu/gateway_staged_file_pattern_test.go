package feishu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagedFileTempPatternNeutralizesUnsafeFileNameCharacters(t *testing.T) {
	cases := map[string]string{
		"":                 "codex-remote-file-*",
		"   ":              "codex-remote-file-*",
		"spec.pdf":         "spec.pdf-*",
		"a:b.pdf":          "a-b.pdf-*",
		`what?*.txt`:       "what--.txt-*",
		`q"u<o>t|e.txt`:    "q-u-o-t-e.txt-*",
		"dir/sub\\name.go": "dir-sub-name.go-*",
		"line\nbreak\t.md": "line-break-.md-*",
	}
	for name, want := range cases {
		if got := stagedFileTempPattern(name); got != want {
			t.Errorf("stagedFileTempPattern(%q) = %q, want %q", name, got, want)
		}
	}
}

// On NTFS a ':' in the pattern would create an empty file "a" carrying the data
// in an alternate stream, leaving a stub behind after the move. The staged file
// must be the only entry and must hold the data itself.
func TestStagedFileTempPatternCreatesSingleRegularFileForColonName(t *testing.T) {
	dir := t.TempDir()
	file, err := os.CreateTemp(dir, stagedFileTempPattern("a:b.pdf"))
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	if _, err := file.WriteString("payload"); err != nil {
		t.Fatalf("write staged file: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close staged file: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one staged entry, got %d", len(entries))
	}
	name := entries[0].Name()
	if !strings.HasPrefix(name, "a-b.pdf-") {
		t.Fatalf("staged file name = %q, want prefix %q", name, "a-b.pdf-")
	}
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() != int64(len("payload")) {
		t.Fatalf("staged file size = %d, want %d", info.Size(), len("payload"))
	}
}
