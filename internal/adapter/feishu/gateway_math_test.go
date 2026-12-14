package feishu

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/mathimage"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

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
		return []mathimage.Result{{PNG: []byte("inline")}, {PNG: []byte("display")}}
	}
	g.uploadImageBytesFn = func(_ context.Context, data []byte) (string, error) { uploads++; return "img_v3_" + string(data), nil }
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
		return []mathimage.Result{{PNG: []byte("ok")}, {Err: errors.New("unsupported")}, {PNG: []byte("upload-fail")}}
	}
	g.uploadImageBytesFn = func(_ context.Context, data []byte) (string, error) {
		if string(data) != "ok" {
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
		return []mathimage.Result{{PNG: []byte("png")}}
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
