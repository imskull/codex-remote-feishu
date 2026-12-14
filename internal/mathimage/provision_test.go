package mathimage

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCompleteRuntimeSkipsProvisioningWithoutNodeOnPath(t *testing.T) {
	dir := t.TempDir()
	node, browser := "node", "headless_shell"
	if runtime.GOOS == "windows" {
		node += ".exe"
		browser += ".exe"
	}
	browserPath := filepath.Join("browsers", "chromium_headless_shell-1194", "chrome-test", browser)
	for _, file := range []string{"runtime-version", node, "render.cjs", "node_modules/playwright/package.json", "node_modules/playwright-core/package.json", "node_modules/katex/dist/katex.min.js", "node_modules/katex/dist/katex.min.css", browserPath} {
		target := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("1"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime-version"), []byte(runtimeFingerprint()), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_REMOTE_MATHIMAGE_RUNTIME", dir)
	t.Setenv("PATH", "")
	if err := Provision(context.Background()); err != nil {
		t.Fatalf("complete runtime must not run npm: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime-version"), []byte("1"), 0644); err != nil {
		t.Fatal(err)
	}
	if runtimeComplete(dir) {
		t.Fatal("old renderer fingerprint must invalidate runtime")
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime-version"), []byte(runtimeFingerprint()), 0644); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{node, browserPath} {
		target := filepath.Join(dir, file)
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if runtimeComplete(dir) {
			t.Fatalf("missing %s should invalidate runtime", file)
		}
		if err := Provision(context.Background()); err == nil {
			t.Fatalf("missing %s should attempt provisioning", file)
		}
		if err := os.WriteFile(target, []byte("1"), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProvisionCancellationCleansOwnedLockAndStaging(t *testing.T) {
	if os.Getenv("CODEX_MATHIMAGE_SMOKE") != "1" {
		t.Skip("requires installed Node")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "runtime")
	fakeNPM := filepath.Join(root, "npm.cjs")
	if err := os.WriteFile(fakeNPM, []byte("setInterval(() => {}, 1000);"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_REMOTE_MATHIMAGE_RUNTIME", dir)
	t.Setenv("npm_execpath", fakeNPM)
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	if err := Provision(ctx); err == nil {
		t.Fatal("expected interrupted provisioning")
	}
	if _, err := os.Stat(dir + ".provision-lock"); !os.IsNotExist(err) {
		t.Fatal("cancelled provisioning retained lock")
	}
	stages, err := filepath.Glob(dir + ".staging-*")
	if err != nil || len(stages) != 0 {
		t.Fatalf("cancelled staging remained: %v, %v", stages, err)
	}
}

func TestProvisionLockCleanupOnlyOwnsItsStaging(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	token, release, err := acquireProvisionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	stage := dir + ".staging-" + token
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	other := dir + ".staging-other"
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	cleanupProvisionLock(dir, "different-owner")
	if _, err := os.Stat(stage); err != nil {
		t.Fatal("another owner cleaned this attempt")
	}
	release()
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("owned staging remained")
	}
	if _, err := os.Stat(dir + ".provision-lock"); !os.IsNotExist(err) {
		t.Fatal("owned lock remained")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unowned staging removed")
	}
	_, release, err = acquireProvisionLock(dir)
	if err != nil {
		t.Fatal("cleanup prevented subsequent repair", err)
	}
	release()
}
