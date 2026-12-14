package mathimage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionCleanupRecoversInterruptedSwap(t *testing.T) {
	for _, installed := range []bool{false, true} {
		name := "between-renames"
		if installed {
			name = "after-swap"
		}
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "runtime")
			token, release, err := acquireProvisionLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			backup := dir + ".previous-" + token
			if err := os.Mkdir(backup, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(backup, "contents"), []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			stage := dir + ".staging-" + token
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			if installed {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "contents"), []byte("new"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			release()
			got, err := os.ReadFile(filepath.Join(dir, "contents"))
			if err != nil {
				t.Fatal(err)
			}
			want := "old"
			if installed {
				want = "new"
			}
			if string(got) != want {
				t.Fatalf("runtime=%q want %q", got, want)
			}
			for _, removed := range []string{backup, stage, dir + ".provision-lock"} {
				if _, err := os.Stat(removed); !os.IsNotExist(err) {
					t.Fatalf("recovery artifact remained: %s", removed)
				}
			}
		})
	}
}
