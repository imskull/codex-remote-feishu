package mathimage

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"testing"
)

func TestRuntimeFormulaSize(t *testing.T) {
	if os.Getenv("CODEX_MATHIMAGE_SMOKE") != "1" {
		t.Skip("requires provisioned runtime")
	}
	formulas := []Formula{{Source: `x^2+\sqrt{y}`, Display: true}, {Source: `x^2+\sqrt{y}`}}
	// Physical pixel measurements from the previous 20px display / 16px inline
	// renderer, using the pinned KaTeX and Chromium runtime and this expression.
	baseline := []struct{ height, inkWidth, inkHeight int }{{176, 171, 57}, {66, 137, 46}}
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
		if img.Bounds().Dx() != 1160 {
			t.Errorf("formula %d: canvas width %d; need 1160 to prevent Lark magnification", i, img.Bounds().Dx())
		}
		for _, dimension := range []struct {
			name        string
			got, before int
		}{{"canvas height", img.Bounds().Dy(), baseline[i].height}, {"ink width", ink.Dx(), baseline[i].inkWidth}, {"ink height", ink.Dy(), baseline[i].inkHeight}} {
			// Allow three physical pixels for line-box/screenshot rounding and small-glyph
			// antialiasing; a missing formula still fails the ink bounds checks.
			want := float64(dimension.before) / 5
			if float64(dimension.got) < want-3 || float64(dimension.got) > want+3 {
				t.Errorf("formula %d %s = %d, want one-fifth of %d (%.1f +/- 3 pixels)", i, dimension.name, dimension.got, dimension.before, want)
			}
		}
		t.Logf("formula %d canvas %v ink %v (%dx%d)", i, img.Bounds(), ink, ink.Dx(), ink.Dy())
	}
}
