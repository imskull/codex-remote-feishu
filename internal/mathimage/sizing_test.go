package mathimage

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"testing"
)

func TestRuntimeFormulaTightCrop(t *testing.T) {
	if os.Getenv("CODEX_MATHIMAGE_SMOKE") != "1" {
		t.Skip("requires provisioned runtime")
	}
	formulas := []Formula{{Source: `x^2+\sqrt{y}`, Display: true}, {Source: `x^2+\sqrt{y}`}, {Source: `CAGR=\left(\frac{Final\ Value}{Initial\ Value}\right)^{1/Years}-1`, Display: true}}
	// Physical pixel measurements from the previous 20px display / 16px inline
	// renderer, using the pinned KaTeX and Chromium runtime and this expression.
	baseline := []struct{ inkWidth, inkHeight int }{{171, 57}, {137, 46}}
	for i, result := range New().Render(context.Background(), formulas) {
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		img, err := png.Decode(bytes.NewReader(result.PNG))
		if err != nil {
			t.Fatal(err)
		}
		ink := image.Rectangle{}
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if r < 0xc000 || g < 0xc000 || b < 0xc000 {
					ink = ink.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		if ink.Empty() {
			t.Fatalf("formula %d has no visible glyphs", i)
		}
		left, right := ink.Min.X-img.Bounds().Min.X, img.Bounds().Max.X-ink.Max.X
		if left < 1 || left > 10 || right < 1 || right > 10 {
			t.Errorf("formula %d horizontal padding left=%d right=%d; want 1..10 pixels (padding plus glyph side bearings)", i, left, right)
		}
		if ink.Min.Y <= img.Bounds().Min.Y || ink.Max.Y >= img.Bounds().Max.Y {
			t.Errorf("formula %d glyphs touch vertical canvas edges: %v in %v", i, ink, img.Bounds())
		}
		if i < len(baseline) {
			// Preserve readable glyph dimensions, allowing rasterization rounding.
			if ink.Dx() < baseline[i].inkWidth-3 || ink.Dx() > baseline[i].inkWidth+3 || ink.Dy() < baseline[i].inkHeight-3 || ink.Dy() > baseline[i].inkHeight+3 {
				t.Errorf("formula %d glyphs %dx%d differ from original readable size %dx%d", i, ink.Dx(), ink.Dy(), baseline[i].inkWidth, baseline[i].inkHeight)
			}
		}
		t.Logf("formula %d canvas %v ink %v (%dx%d)", i, img.Bounds(), ink, ink.Dx(), ink.Dy())
	}
}
