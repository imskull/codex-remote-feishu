// Package mathimage renders untrusted LaTeX using a pre-provisioned local runtime.
// Sending a message never installs dependencies or accesses the network.
package mathimage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/execlaunch"
)

const MaxFormulas = 64
const MaxSourceBytes = 8192

type Formula struct {
	Source  string `json:"source"`
	Display bool   `json:"display"`
}
type Result struct {
	PNG []byte
	Err error
}
type Renderer struct{ RuntimeDir string }

func New() *Renderer { return &Renderer{} }

func runtimeDir() string {
	if dir := os.Getenv("CODEX_REMOTE_MATHIMAGE_RUNTIME"); dir != "" {
		return dir
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Join(filepath.Dir(executable), "mathimage")
		if _, err := os.Stat(filepath.Join(dir, "render.cjs")); err == nil {
			return dir
		}
	}
	if home, err := os.UserCacheDir(); err == nil {
		return filepath.Join(home, "codex-remote", "mathimage-v1")
	}
	return ""
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("renderer output exceeds limit")
	}
	return b.Buffer.Write(p)
}

// Render preserves input order and returns a result for every formula, including
// invalid inputs and runtime failures. A fresh browser isolates each batch.
func (r *Renderer) Render(ctx context.Context, formulas []Formula) []Result {
	results := make([]Result, len(formulas))
	fail := func(err error) []Result {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	if len(formulas) == 0 {
		return results
	}
	if len(formulas) > MaxFormulas {
		return fail(errors.New("too many formulas"))
	}
	valid := make([]Formula, 0, len(formulas))
	indices := make([]int, 0, len(formulas))
	for i, f := range formulas {
		if len(f.Source) > MaxSourceBytes {
			results[i].Err = errors.New("formula exceeds 8 KiB")
			continue
		}
		valid = append(valid, f)
		indices = append(indices, i)
	}
	if len(valid) == 0 {
		return results
	}
	dir := r.RuntimeDir
	if dir == "" {
		dir = runtimeDir()
	}
	// A newer card layout must not consume an older padded renderer while an
	// install/upgrade is still provisioning its replacement. Keep text fallback
	// available until the local helper matches the binary's embedded assets.
	marker, err := os.ReadFile(filepath.Join(dir, "runtime-version"))
	if err != nil || string(marker) != runtimeFingerprint() {
		return fail(errors.New("math runtime version unavailable or outdated; provision the matching runtime"))
	}
	node := filepath.Join(dir, "node")
	if runtime.GOOS == "windows" {
		node += ".exe"
	}
	for _, file := range []string{node, filepath.Join(dir, "render.cjs")} {
		if _, err := os.Stat(file); err != nil {
			for _, i := range indices {
				results[i].Err = fmt.Errorf("math runtime unavailable: %w", err)
			}
			return results
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := execlaunch.Command(node, filepath.Join(dir, "render.cjs"))
	prepareProcess(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PLAYWRIGHT_BROWSERS_PATH="+filepath.Join(dir, "browsers"))
	input, err := cmd.StdinPipe()
	if err != nil {
		return fail(err)
	}
	var out = limitedBuffer{limit: 32 << 20}
	var stderr = limitedBuffer{limit: 4096}
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		return fail(fmt.Errorf("start math renderer: %w", err))
	}
	var once sync.Once
	closeInput := func() { once.Do(func() { _ = input.Close() }) }
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			closeInput()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				killProcessTree(cmd)
			}
		case <-done:
		}
	}()
	if err = json.NewEncoder(input).Encode(valid); err != nil {
		closeInput()
	}
	waitErr := cmd.Wait()
	close(done)
	closeInput()
	<-stopped
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	if err != nil {
		return fail(err)
	}
	if waitErr != nil {
		return fail(fmt.Errorf("math renderer failed: %w", waitErr))
	}
	var wire []struct {
		PNG   []byte `json:"png"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &wire); err != nil || len(wire) != len(valid) {
		return fail(errors.New("invalid math renderer response"))
	}
	for n, item := range wire {
		i := indices[n]
		if item.Error != "" {
			results[i].Err = errors.New(item.Error)
			continue
		}
		config, err := png.DecodeConfig(bytes.NewReader(item.PNG))
		if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 3200 || config.Height > 2400 {
			results[i].Err = errors.New("invalid math PNG")
			continue
		}
		results[i].PNG = item.PNG
	}
	return results
}

var _ io.Writer = (*limitedBuffer)(nil)
