package feishu

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestFinalMathDetection(t *testing.T) {
	tests := []struct {
		name, source string
		count        int
		display      bool
	}{
		{"inline dollar", `A $E=mc^2$ formula.`, 1, false},
		{"inline parens", `A \(x_i^2\) formula.`, 1, false},
		{"display dollars", "Before\n$$\\frac{a}{b}$$\nAfter", 1, true},
		{"display brackets", "\\[\nCAGR=\\left(\\frac{Final\\ Value}{Initial\\ Value}\\right)^{1/Years}-1\n\\]", 1, true},
		{"multiple", `$x$ and \(y\) and $$z$$`, 3, false},
		{"currency", `It costs $20 or $30, total $50.`, 0, false},
		{"escaped", `Literal \$x\$ and \\(y\\).`, 0, false},
		{"unmatched", `$abc and \(xyz`, 0, false},
		{"empty", `$ $ and $$$$ and \( \)`, 0, false},
		{"code span", "`$x$` and ``\\(y\\)``", 0, false},
		{"code fence", "```latex\n$$x$$\n```\n$x$", 1, false},
		{"links", `[math $x$](https://example.com/$x$) ![$y$](img_key)`, 0, false},
		{"bare links", `https://example.com/$x$ and <http://example.com/$y$>`, 0, false},
		{"multiline inline", "$x\ny$", 0, false},
		{"table", "| Variable | Value |\n|---|---|\n| $w_i$ | $\\frac{a}{b}$ |", 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			protected, formulas := protectFinalMath(tt.source)
			if len(formulas) != tt.count {
				t.Fatalf("got %d formulas, want %d", len(formulas), tt.count)
			}
			if len(formulas) > 0 && formulas[0].Display != tt.display {
				t.Fatal("wrong display mode")
			}
			restored := replaceFinalMath(protected, formulas, func(f finalMathFormula) string { return f.Raw })
			if restored != tt.source {
				t.Fatalf("source changed: %q", restored)
			}
		})
	}
}

func TestFinalMathLimits(t *testing.T) {
	_, formulas := protectFinalMath(strings.Repeat(`$x$ `, finalMathLimit+3))
	if len(formulas) != finalMathLimit {
		t.Fatalf("formula count %d", len(formulas))
	}
	source := `$$` + strings.Repeat("x", finalMathSourceLimit+1) + `$$`
	protected, formulas := protectFinalMath(source)
	if protected != source || len(formulas) != 0 {
		t.Fatal("oversized formula must stay literal")
	}
}

func TestFinalMathEscapeHeavyFallbackFitsTransport(t *testing.T) {
	source := "Before\n\n$$" + strings.Repeat(`\`, finalMathSourceLimit-2) + "$$\n\nAfter"
	ops := projectFinalReplyCards("app", "s", "oc", "", "Final", "", source, nil)
	var restored strings.Builder
	for _, op := range ops {
		if !feishuInteractiveMessageTransportFits(renderOperationCard(op, cardEnvelopeV2)) {
			t.Fatal("escape-heavy formula exceeded card transport budget")
		}
		restored.WriteString(replaceFinalMath(op.CardBody, op.finalMath, func(f finalMathFormula) string { return f.Raw }))
	}
	if restored.String() != source {
		t.Fatal("escape-heavy formula fallback lost source")
	}
}

func TestFinalMathProjectionSplitsWithoutLosingSource(t *testing.T) {
	formula := "\\[\n\\begin{aligned}a &= b+c \\\\ d &= e\\end{aligned}\n\\]"
	source := strings.Repeat("A long explanatory paragraph. ", 1700) + "\n\n" + formula + "\n\n" + strings.Repeat("Trailing explanation. ", 1700)
	ops := projectFinalReplyCards("app-1", "surface-1", "oc_1", "", "Final", "", source, nil)
	if len(ops) < 2 {
		t.Fatal("expected overflow cards")
	}
	var restored strings.Builder
	mathCount := 0
	for _, op := range ops {
		payload := renderOperationCard(op, cardEnvelopeV2)
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "CRFMATH_") {
			t.Fatal("internal marker leaked")
		}
		if !feishuInteractiveMessageTransportFits(payload) {
			t.Fatal("fallback exceeds transport budget")
		}
		mathCount += len(op.finalMath)
		if len(op.finalMath) > 0 && op.finalMath[0].Raw != formula {
			t.Fatal("formula split or changed")
		}
		// Recover chunk sources independently of the primary preview anchor.
		restored.WriteString(replaceFinalMath(op.CardBody, op.finalMath, func(f finalMathFormula) string { return f.Raw }))
	}
	if mathCount != 1 {
		t.Fatalf("formula appears %d times", mathCount)
	}
	if restored.String() != source {
		t.Fatal("split cards lost or duplicated content")
	}
}

func TestFinalMathDocumentUsesImageReferencesAndLiteralFallback(t *testing.T) {
	source := `Inline $x^2$ and display \[\frac{a}{b}\].`
	ops := projectFinalReplyCards("app", "s", "oc", "", "Final", "", source, nil)
	op := ops[0]
	op.finalMathImages = map[finalMathCacheKey]finalMathAsset{{Source: "x^2"}: {Key: "img_v3_inline", Width: 60, Height: 20}, {Source: `\frac{a}{b}`, Display: true}: {Key: "img_v3_display", Width: 100, Height: 40}}
	data, _ := json.Marshal(renderOperationCard(op, cardEnvelopeV2))
	if !strings.Contains(string(data), "img_v3_inline") || !strings.Contains(string(data), "img_v3_display") {
		t.Fatalf("missing images: %s", data)
	}
	if strings.Contains(string(data), "CRFMATH_") {
		t.Fatal("marker leaked")
	}
	op.finalMathImages = nil
	data, _ = json.Marshal(renderOperationCard(op, cardEnvelopeV2))
	if !strings.Contains(string(data), "`$x^2$`") {
		t.Fatalf("missing literal fallback: %s", data)
	}
	if op.FinalSourceBody() != source {
		t.Fatal("preview source must preserve original math")
	}
}

func TestFinalMathSafeSplit(t *testing.T) {
	protected, formulas := protectFinalMath(`$x$`)
	if got := finalMathSafeSplit("before"+protected+"after", 15, formulas...); got != 6 {
		t.Fatalf("split offset %d", got)
	}
	if got := finalMathSafeSplit(protected+"after", 10, formulas...); got != len(protected) {
		t.Fatalf("leading formula split offset %d", got)
	}
	if got := finalMathSafeSplit("CRFMATH_literal_ENDMATH", 10); got != 10 {
		t.Fatal("literal user text must not become an atomic marker")
	}
}

func TestFinalMathNativeImagesFitOverflowTransport(t *testing.T) {
	var source strings.Builder
	for i := 0; i < finalMathLimit; i++ {
		fmt.Fprintf(&source, "**Explanation %d** %s $x_{%d}$ tail.\n\n", i, strings.Repeat("text ", 100), i)
	}
	ops := projectFinalReplyCards("app", "s", "oc", "", "Final", "", source.String(), nil)
	if len(ops) < 2 {
		t.Fatal("expected overflow")
	}
	imageCount := 0
	var restored strings.Builder
	for _, op := range ops {
		op.finalMathImages = make(map[finalMathCacheKey]finalMathAsset)
		for _, f := range op.finalMath {
			op.finalMathImages[finalMathCacheKey{f.Source, f.Display}] = finalMathAsset{Key: strings.Repeat("x", 200), Width: 580, Height: 999}
		}
		payload := renderOperationCard(op, cardEnvelopeV2)
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !feishuInteractiveMessageTransportFits(payload) {
			t.Fatalf("native image card exceeds transport budget: %d bytes", len(data))
		}
		if strings.Contains(string(data), "CRFMATH_") {
			t.Fatal("marker leaked")
		}
		imageCount += strings.Count(string(data), `"tag":"img"`)
		restored.WriteString(replaceFinalMath(op.CardBody, op.finalMath, func(f finalMathFormula) string { return f.Raw }))
	}
	if imageCount != finalMathLimit {
		t.Fatalf("rendered %d images", imageCount)
	}
	if restored.String() != source.String() {
		t.Fatal("overflow lost source tail")
	}
}
