package mathimage

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/execlaunch"
)

//go:embed assets/*
var assets embed.FS

// Provision installs the pinned offline runtime during install/upgrade. Node
// and npm must be installed on the provisioning host; no credentials change.
func Provision(ctx context.Context) error {
	dir := runtimeDir()
	if dir == "" {
		return fmt.Errorf("cannot locate math runtime cache")
	}
	if runtimeComplete(dir) {
		return nil
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("math renderer provisioning requires Node.js and npm: %w", err)
	}
	temporary, err := os.MkdirTemp("", "codex-mathimage-provision-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	for _, file := range []string{"package.json", "package-lock.json", "render.cjs", "provision.cjs"} {
		data, err := assets.ReadFile("assets/" + file)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(temporary, file), data, 0600); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	token, release, err := acquireProvisionLock(dir)
	if err != nil {
		return err
	}
	defer release()
	cmd := execlaunch.Command(node, filepath.Join(temporary, "provision.cjs"), dir)
	cmd.Env = append(os.Environ(), "CODEX_MATHIMAGE_PROVISION_TOKEN="+token)
	prepareProcess(cmd)
	var output = limitedBuffer{limit: 1 << 20}
	var errorOutput = limitedBuffer{limit: 1 << 20}
	cmd.Stdout = &output
	cmd.Stderr = &errorOutput
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start math provisioning: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		killProcessTree(cmd)
		<-done
		return ctx.Err()
	case err := <-done:
		if err != nil {
			diagnostic := output.String() + "\n" + errorOutput.String()
			if len(diagnostic) > 3000 {
				diagnostic = diagnostic[len(diagnostic)-3000:]
			}
			return fmt.Errorf("provision math renderer: %w: %s", err, strings.TrimSpace(diagnostic))
		}
	}
	return os.WriteFile(filepath.Join(dir, "runtime-version"), []byte(runtimeFingerprint()), 0644)
}

// Match provision.cjs byte-for-byte: dependency lock followed by render helper.
// Updating either invalidates an installed runtime even when dependencies stay
// pinned, ensuring renderer fixes reach existing installations.
func runtimeFingerprint() string {
	hash := sha256.New()
	for _, name := range []string{"package-lock.json", "render.cjs"} {
		data, _ := assets.ReadFile("assets/" + name)
		_, _ = hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// A version marker alone cannot establish that a copied/extracted runtime is
// usable. Validate its pinned executable and dependency payload before skipping
// provisioning, without launching npm or accessing the network.
func runtimeComplete(dir string) bool {
	marker, err := os.ReadFile(filepath.Join(dir, "runtime-version"))
	if err != nil || string(marker) != runtimeFingerprint() {
		return false
	}
	node, browser := "node", "headless_shell"
	if runtime.GOOS == "windows" {
		node += ".exe"
		browser += ".exe"
	}
	required := []string{node, "render.cjs", "node_modules/playwright/package.json", "node_modules/playwright-core/package.json", "node_modules/katex/dist/katex.min.js", "node_modules/katex/dist/katex.min.css"}
	for _, file := range required {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file)))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	// Chromium revision 1194 is pinned by Playwright 1.56.1's lockfile.
	matches, _ := filepath.Glob(filepath.Join(dir, "browsers", "chromium_headless_shell-1194", "chrome-*", browser))
	for _, file := range matches {
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return true
		}
	}
	return false
}
