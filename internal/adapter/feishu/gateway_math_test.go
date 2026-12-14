package feishu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/mathimage"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func mathTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.White)
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func mathTestGateway(t *testing.T) (*LiveGateway, *[]string) {
	t.Helper()
	g := NewLiveGateway(LiveGatewayConfig{GatewayID: "app-1"})
	var sent []string
	g.createMessageFn = func(_ context.Context, _, _, kind, body string) (*larkim.CreateMessageResp, error) {
		if kind != "interactive" {
			t.Errorf("wrong message kind %s", kind)
		}
		sent = append(sent, body)
		return &larkim.CreateMessageResp{CodeError: larkcore.CodeError{Code: 0}, Data: &larkim.CreateMessageRespData{MessageId: stringRef("om-math")}}, nil
	}
	g.patchMessageFn = func(_ context.Context, _, body string) (*larkim.PatchMessageResp, error) {
		sent = append(sent, body)
		return &larkim.PatchMessageResp{CodeError: larkcore.CodeError{Code: 0}}, nil
	}
	return g, &sent
}

func TestGatewayFinalMathBatchCacheAndUpdate(t *testing.T) {
	g, sent := mathTestGateway(t)
	renders, uploads := 0, 0
	g.renderMathFn = func(_ context.Context, formulas []mathimage.Formula) []mathimage.Result {
		renders++
		if len(formulas) != 2 {
			t.Fatalf("expected two unique formulas, got %d", len(formulas))
		}
		return []mathimage.Result{{PNG: mathTestPNG(t, 120, 40)}, {PNG: mathTestPNG(t, 200, 80)}}
	}
	g.uploadImageBytesFn = func(_ context.Context, data []byte) (string, error) {
		uploads++
		return []string{"img_v3_inline", "img_v3_display"}[uploads-1], nil
	}
	ops := projectFinalReplyCards("app-1", "s", "oc_1", "", "Final", "", `$x$ and $x$ and \[y\]`, nil)
	if err := g.Apply(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	ops[0].Kind = OperationUpdateCard
	ops[0].MessageID = "om-math"
	if err := g.Apply(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	if renders != 1 || uploads != 2 || len(*sent) != 2 {
		t.Fatalf("renders=%d uploads=%d sends=%d", renders, uploads, len(*sent))
	}
	for _, body := range *sent {
		if strings.Count(body, "img_v3_inline") != 2 || !strings.Contains(body, "img_v3_display") {
			t.Fatalf("missing image references: %s", body)
		}
		if strings.Contains(body, "CRFMATH_") {
			t.Fatal("marker leaked")
		}
	}
}

func TestGatewayFinalMathPartialFailureStillSends(t *testing.T) {
	g, sent := mathTestGateway(t)
	g.renderMathFn = func(_ context.Context, _ []mathimage.Formula) []mathimage.Result {
		return []mathimage.Result{{PNG: mathTestPNG(t, 120, 40)}, {Err: errors.New("unsupported")}, {PNG: mathTestPNG(t, 200, 80)}}
	}
	g.uploadImageBytesFn = func(_ context.Context, data []byte) (string, error) {
		if !bytes.Equal(data, mathTestPNG(t, 120, 40)) {
			return "", errors.New("upload failed")
		}
		return "img_v3_ok", nil
	}
	ops := projectFinalReplyCards("app-1", "s", "oc_1", "", "Final", "", `$x$ $y$ $z$`, nil)
	if err := g.Apply(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "img_v3_ok") || !strings.Contains((*sent)[0], "`$y$`") || !strings.Contains((*sent)[0], "`$z$`") {
		t.Fatalf("partial failure did not preserve reply: %v", *sent)
	}
}

func TestGatewayFinalMathScopeAndRouteValidation(t *testing.T) {
	g, sent := mathTestGateway(t)
	g.renderMathFn = func(context.Context, []mathimage.Formula) []mathimage.Result {
		t.Fatal("unexpected rendering")
		return nil
	}
	if err := g.Apply(t.Context(), []Operation{{Kind: OperationSendCard, ChatID: "oc_1", CardTitle: "System", CardBody: `$x$`}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*sent)[0], "$x$") {
		t.Fatal("system card text changed")
	}
	ops := projectFinalReplyCards("other-app", "s", "oc_1", "", "Final", "", `$x$`, nil)
	if err := g.Apply(t.Context(), ops); err == nil {
		t.Fatal("expected gateway mismatch")
	}
}

func TestGatewayFinalMathCacheIsBoundedAndGatewayScoped(t *testing.T) {
	g, _ := mathTestGateway(t)
	g.renderMathFn = func(_ context.Context, formulas []mathimage.Formula) []mathimage.Result {
		return []mathimage.Result{{PNG: mathTestPNG(t, 120, 40)}}
	}
	uploads := 0
	g.uploadImageBytesFn = func(context.Context, []byte) (string, error) { uploads++; return "img_v3_ok", nil }
	for i := 0; i < finalMathCacheLimit+1; i++ {
		ops := projectFinalReplyCards("app-1", "s", "oc_1", "", "Final", "", `$`+strings.Repeat("x", i+1)+`$`, nil)
		g.prepareFinalMath(t.Context(), ops)
	}
	if len(g.mathCache) != finalMathCacheLimit || len(g.mathCacheOrder) != finalMathCacheLimit {
		t.Fatal("unbounded cache")
	}
	ops := projectFinalReplyCards("app-1", "s", "oc_1", "", "Final", "", `$x$`, nil)
	g.prepareFinalMath(t.Context(), ops)
	if uploads != finalMathCacheLimit+2 {
		t.Fatal("oldest cache entry was not evicted")
	}
	g2, _ := mathTestGateway(t)
	g2.renderMathFn = g.renderMathFn
	g2.uploadImageBytesFn = g.uploadImageBytesFn
	g2.prepareFinalMath(t.Context(), ops)
	if uploads != finalMathCacheLimit+3 {
		t.Fatal("image key cache leaked across gateways")
	}
}

func TestGatewayFinalMathTimeoutStillDeliversFallback(t *testing.T) {
	g, sent := mathTestGateway(t)
	g.renderMathFn = func(ctx context.Context, _ []mathimage.Formula) []mathimage.Result {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("renderer must have a deadline")
		}
		return []mathimage.Result{{Err: context.DeadlineExceeded}}
	}
	ops := projectFinalReplyCards("app-1", "s", "oc_1", "", "Final", "", `\[x\]`, nil)
	if err := g.Apply(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 || strings.Contains((*sent)[0], "CRFMATH_") {
		t.Fatal("fallback not sent")
	}
}

func TestGatewayFinalMathRejectsInvalidImageKeys(t *testing.T) {
	for _, key := range []string{"", strings.Repeat("x", 201), "img_key)injected", "img_key\nline"} {
		if validFinalMathImageKey(key) {
			t.Errorf("accepted malformed image key %q", key)
		}
	}
	if !validFinalMathImageKey("img_v3_1234-5678") {
		t.Fatal("rejected a valid image key")
	}
}

func TestFinalMathNativeImageSize(t *testing.T) {
	for _, tt := range []struct{ w, h, wantW, wantH int }{{121, 41, 61, 21}, {4000, 2000, 580, 290}, {2000, 8000, 250, 999}, {1, 1, 1, 1}} {
		got := finalMathImageAsset("img", tt.w, tt.h)
		if got.Width != tt.wantW || got.Height != tt.wantH {
			t.Errorf("%dx%d: %v", tt.w, tt.h, got)
		}
	}
}

func TestFinalMathNativeLayoutPreservesMarkdown(t *testing.T) {
	tests := []struct {
		source  string
		images  int
		literal string
	}{
		{"before $x$ after", 1, ""},
		{"**CAGR** formula $x$ after", 1, "**CAGR** formula "},
		{"**formula $x$ here**", 0, "**formula `$x$` here**"},
		{"| Formula | Value |\n|---|---|\n| $x$ | yes |", 0, "| `$x$` | yes |"},
		{"- $x$", 0, "- `$x$`"},
		{"# $x$", 0, "# `$x$`"},
	}
	for _, tt := range tests {
		t.Run(tt.source, func(t *testing.T) {
			source, fs := protectFinalMath(tt.source)
			raw := newRawCardComponent(map[string]any{"tag": "hr"})
			doc := &cardDocument{Components: []cardComponent{cardMarkdownComponent{Content: source}, raw}}
			resolved := resolveFinalMathDocument(doc, fs, map[finalMathCacheKey]finalMathAsset{{Source: "x"}: {Key: "img_x", Width: 60, Height: 20}})
			images := 0
			var text strings.Builder
			for _, c := range resolved.Components {
				element := c.renderCardComponent(cardEnvelopeV2)
				if element["tag"] == "img" {
					images++
					if element["size"] != "60px 20px" || element["margin"] != "0px" || element["scale_type"] != "crop_center" || element["align"] != nil {
						t.Fatalf("unexpected image layout: %v", element)
					}
				}
				text.WriteString(fmt.Sprint(element["content"]))
			}
			if images != tt.images || (tt.literal != "" && !strings.Contains(text.String(), tt.literal)) || strings.Contains(text.String(), "CRFMATH_") {
				t.Fatalf("images=%d text=%q", images, text.String())
			}
			if resolved.Components[len(resolved.Components)-1].renderCardComponent(cardEnvelopeV2)["tag"] != "hr" {
				t.Fatal("raw component changed")
			}
		})
	}
}

func TestGatewayFinalMathInvalidPNGPreservesFallback(t *testing.T) {
	g, sent := mathTestGateway(t)
	g.renderMathFn = func(context.Context, []mathimage.Formula) []mathimage.Result {
		return []mathimage.Result{{PNG: []byte("not png")}}
	}
	g.uploadImageBytesFn = func(context.Context, []byte) (string, error) { t.Fatal("invalid PNG uploaded"); return "", nil }
	if err := g.Apply(t.Context(), projectFinalReplyCards("app-1", "s", "oc", "", "Final", "", `$x$`, nil)); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "`$x$`") || strings.Contains((*sent)[0], "CRFMATH_") {
		t.Fatalf("invalid image fallback: %v", *sent)
	}
}

func TestFinalMathNativeComponentsKeepOrder(t *testing.T) {
	source, formulas := protectFinalMath("Before\n\n$x$\n\nBetween $y$ After")
	doc := &cardDocument{Components: []cardComponent{cardMarkdownComponent{Content: source}}}
	doc = resolveFinalMathDocument(doc, formulas, map[finalMathCacheKey]finalMathAsset{{Source: "x"}: {Key: "img_x", Width: 60, Height: 20}, {Source: "y"}: {Key: "img_y", Width: 60, Height: 20}})
	if len(doc.Components) != 5 {
		t.Fatalf("got %d components", len(doc.Components))
	}
	for i, want := range []string{"Before", "img_x", "Between ", "img_y", " After"} {
		data := doc.Components[i].renderCardComponent(cardEnvelopeV2)
		got := data["content"]
		if i%2 == 1 {
			got = data["img_key"]
		}
		if got != want {
			t.Errorf("component %d=%v, want %q", i, got, want)
		}
	}
}

func TestFinalMathNativeSplitDoesNotCreateMarkdownBlocks(t *testing.T) {
	for _, source := range []string{
		"Value $x$ - positive",
		"$x$ # heading",
		"$x$ 1. ordered",
		"---$x$ tail",
		"Value $x$ --- $y$ tail",
		"Value $x$ > quote",
		"Value $x$     indented code",
	} {
		t.Run(source, func(t *testing.T) {
			protected, formulas := protectFinalMath(source)
			keys := make(map[finalMathCacheKey]finalMathAsset)
			for _, formula := range formulas {
				keys[finalMathCacheKey{formula.Source, formula.Display}] = finalMathAsset{Key: "img_x", Width: 60, Height: 20}
			}
			doc := resolveFinalMathDocument(&cardDocument{Components: []cardComponent{cardMarkdownComponent{Content: protected}}}, formulas, keys)
			if len(doc.Components) != 1 {
				t.Fatalf("unsafe paragraph split into %d components", len(doc.Components))
			}
			md, ok := doc.Components[0].(cardMarkdownComponent)
			if !ok {
				t.Fatal("unsafe paragraph became an image")
			}
			want := replaceFinalMath(protected, formulas, finalMathFallback)
			if md.Content != want || strings.Contains(md.Content, "CRFMATH_") {
				t.Fatalf("got %q, want %q", md.Content, want)
			}
		})
	}
}
