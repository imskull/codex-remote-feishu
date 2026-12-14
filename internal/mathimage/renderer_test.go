package mathimage

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLimitsAndMissingRuntime(t *testing.T) {
	r := &Renderer{RuntimeDir: t.TempDir()}
	got := r.Render(context.Background(), []Formula{{Source: strings.Repeat("x", MaxSourceBytes+1)}, {Source: "x"}})
	if len(got) != 2 || got[0].Err == nil || got[1].Err == nil {
		t.Fatalf("invalid fallback: %+v", got)
	}
	if got := r.Render(context.Background(), make([]Formula, MaxFormulas+1)); len(got) != MaxFormulas+1 || got[0].Err == nil {
		t.Fatal("batch limit not enforced")
	}
}

func TestRenderRejectsOlderRuntimeBeforeLaunching(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "runtime-version")
	if err := os.WriteFile(marker, []byte("older-padded-renderer"), 0600); err != nil {
		t.Fatal(err)
	}
	renderer := &Renderer{RuntimeDir: dir}
	results := renderer.Render(t.Context(), []Formula{{Source: "x"}})
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "outdated") {
		t.Fatalf("older renderer was not rejected: %+v", results[0])
	}
	if err := os.WriteFile(marker, []byte(runtimeFingerprint()), 0600); err != nil {
		t.Fatal(err)
	}
	results = renderer.Render(t.Context(), []Formula{{Source: "x"}})
	if results[0].Err == nil || strings.Contains(results[0].Err.Error(), "outdated") {
		t.Fatalf("matching renderer did not proceed to availability checks: %+v", results[0])
	}
}

func TestRuntimePNGSmoke(t *testing.T) {
	if os.Getenv("CODEX_MATHIMAGE_SMOKE") != "1" {
		t.Skip("set CODEX_MATHIMAGE_SMOKE=1 after explicit provisioning")
	}
	formulas := []Formula{
		{Source: `CAGR=\left(\frac{Final\ Value}{Initial\ Value}\right)^{1/Years}-1`, Display: true},
		{Source: `w_i=\frac{1+0.5s_i}{1+\sum_{j=1}^{6}(1+0.5s_j)}`, Display: true},
		{Source: `\text{CAGR}=\left(\frac{V_f}{V_i}\right)^{\frac{1}{n}}-1`, Display: true},
		{Source: `\begin{pmatrix}1&2\\3&4\end{pmatrix}`, Display: true},
		{Source: `\begin{aligned}a&=b+c\\d&=e-f\end{aligned}`, Display: true},
		{Source: `x^2+\sqrt{y}`},
		{Source: `\unknownCommand`},
	}
	got := New().Render(context.Background(), formulas)
	for i := 0; i < len(formulas)-1; i++ {
		if got[i].Err != nil {
			t.Errorf("formula %d: %v", i, got[i].Err)
			continue
		}
		config, err := png.DecodeConfig(bytes.NewReader(got[i].PNG))
		if err != nil {
			t.Fatal(err)
		}
		if config.Width <= 0 || config.Width > 3200 || config.Height <= 0 || config.Height > 2400 {
			t.Errorf("formula %d canvas dimensions %dx%d exceed renderer bounds", i, config.Width, config.Height)
		}
		t.Logf("formula %d PNG %dx%d (%d bytes)", i, config.Width, config.Height, len(got[i].PNG))
	}
	if got[len(got)-1].Err == nil {
		t.Fatal("unsupported command should fail per formula")
	}
}

func TestRuntimeCancellation(t *testing.T) {
	if os.Getenv("CODEX_MATHIMAGE_SMOKE") != "1" {
		t.Skip("requires provisioned runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	got := New().Render(ctx, []Formula{{Source: `\frac{1}{2}`}})
	if got[0].Err == nil {
		t.Fatal("expected cancellation")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("renderer did not stop promptly")
	}
}
