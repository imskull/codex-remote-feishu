package feishu

import (
	"strings"
	"unicode/utf8"

	"github.com/kxn/codex-remote-feishu/internal/core/markdown"
)

type finalReplyChunk struct {
	title        string
	subtitle     string
	sourceBody   string
	renderedBody string
	elements     []map[string]any
	math         []finalMathFormula
}

func splitFinalReplyBodies(rawBody, primaryTitle, primarySubtitle string, primaryElements []map[string]any) []finalReplyChunk {
	rawBody, formulas := protectFinalMath(rawBody)
	// A source within the byte limit can still exceed the transport limit after
	// two JSON-escaping layers. Such literals must remain splittable, rather
	// than becoming an indivisible marker that prevents delivery of the tail.
	protected := formulas[:0]
	for _, formula := range formulas {
		primary := newFinalReplyChunk(primaryTitle, primarySubtitle, formula.Token, primaryElements, formula)
		continuation := newFinalReplyChunk("✅ 最后答复（续）", "", formula.Token, nil, formula)
		if !finalReplyChunkFits(primary) || !finalReplyChunkFits(continuation) {
			rawBody = strings.ReplaceAll(rawBody, formula.Token, formula.Raw)
			continue
		}
		protected = append(protected, formula)
	}
	formulas = protected
	rawBody = normalizeFinalCardSource(rawBody)
	primary := newFinalReplyChunk(primaryTitle, primarySubtitle, rawBody, primaryElements, formulas...)
	if finalReplyChunkFits(primary) {
		return []finalReplyChunk{primary}
	}
	remaining := []string{rawBody}
	chunks := make([]finalReplyChunk, 0, 4)
	first := true
	for len(remaining) > 0 {
		title := primaryTitle
		subtitle := primarySubtitle
		elements := primaryElements
		if !first {
			title = "✅ 最后答复（续）"
			subtitle = ""
			elements = nil
		}
		sourceBody, rest := consumeFinalReplyChunk(remaining, title, subtitle, elements, formulas...)
		if sourceBody == "" {
			break
		}
		chunks = append(chunks, newFinalReplyChunk(title, subtitle, sourceBody, elements, formulas...))
		remaining = rest
		first = false
	}
	if len(chunks) == 0 {
		return []finalReplyChunk{primary}
	}
	return chunks
}

func newFinalReplyChunk(title, subtitle, rawBody string, elements []map[string]any, formulas ...finalMathFormula) finalReplyChunk {
	var present []finalMathFormula
	for _, formula := range formulas {
		if strings.Contains(rawBody, formula.Token) {
			present = append(present, formula)
		}
	}
	return finalReplyChunk{
		title:        strings.TrimSpace(title),
		subtitle:     strings.TrimSpace(subtitle),
		sourceBody:   replaceFinalMath(rawBody, present, func(f finalMathFormula) string { return f.Raw }),
		renderedBody: renderFinalCardMarkdown(rawBody),
		elements:     elements,
		math:         present,
	}
}

func consumeFinalReplyChunk(units []string, title, subtitle string, elements []map[string]any, formulas ...finalMathFormula) (string, []string) {
	queue := append([]string(nil), units...)
	for len(queue) > 0 {
		chunk, rest, ok := packFinalReplyUnits(queue, title, subtitle, elements, formulas...)
		if ok {
			return chunk, rest
		}
		exploded := explodeFinalReplyUnit(queue[0], formulas...)
		if len(exploded) == 1 && exploded[0] == queue[0] {
			prefix, suffix := splitFinalReplyUnitRunes(queue[0], formulas...)
			if prefix == "" {
				return "", nil
			}
			queue = append([]string{prefix, suffix}, queue[1:]...)
			continue
		}
		queue = append(exploded, queue[1:]...)
	}
	return "", nil
}

func packFinalReplyUnits(units []string, title, subtitle string, elements []map[string]any, formulas ...finalMathFormula) (string, []string, bool) {
	var body strings.Builder
	for i, unit := range units {
		candidate := body.String() + unit
		if finalReplyChunkFits(newFinalReplyChunk(title, subtitle, candidate, elements, formulas...)) {
			body.WriteString(unit)
			continue
		}
		if body.Len() == 0 {
			return "", nil, false
		}
		return body.String(), append([]string(nil), units[i:]...), true
	}
	return body.String(), nil, true
}

func finalReplyChunkFits(chunk finalReplyChunk) bool {
	// Reserve both the literal fallback and native image and Markdown component overhead. Actual delivery
	// uses one of them; neither rendering nor upload failure can overflow a card.
	chunk.renderedBody = replaceFinalMath(chunk.renderedBody, chunk.math, func(f finalMathFormula) string {
		return finalMathFallback(f) + strings.Repeat("x", 768)
	})
	op := Operation{
		Kind:            OperationSendCard,
		CardTitle:       chunk.title,
		CardSubtitle:    chunk.subtitle,
		CardSubtitleTag: cardTextTagLarkMarkdown,
		CardBody:        chunk.renderedBody,
		CardThemeKey:    cardThemeFinal,
		CardElements:    chunk.elements,
		cardEnvelope:    cardEnvelopeV2,
		card:            finalReplyCardDocument(chunk.title, chunk.subtitle, chunk.renderedBody, cardThemeFinal, chunk.elements),
	}
	payload := renderOperationCard(op, op.effectiveCardEnvelope())
	return feishuInteractiveMessageTransportFits(payload)
}

func explodeFinalReplyUnit(unit string, formulas ...finalMathFormula) []string {
	if unit == "" {
		return []string{unit}
	}
	if parts := explodeFencedFinalReplyUnit(unit, formulas...); len(parts) > 1 {
		return parts
	}
	if parts := splitPreservingDoubleNewlines(unit); len(parts) > 1 {
		return parts
	}
	if parts := splitPreservingLines(unit); len(parts) > 1 {
		return parts
	}
	prefix, suffix := splitFinalReplyUnitRunes(unit, formulas...)
	if prefix == "" || suffix == "" {
		return []string{unit}
	}
	return []string{prefix, suffix}
}

func explodeFencedFinalReplyUnit(unit string, formulas ...finalMathFormula) []string {
	segments := markdown.SplitFenceSegments(unit)
	if len(segments) != 1 || !segments[0].Fenced || segments[0].Text != unit {
		return nil
	}
	lines := strings.SplitAfter(unit, "\n")
	if len(lines) < 3 {
		return nil
	}
	open := lines[0]
	closeLine := lines[len(lines)-1]
	openChar, openCount, openOK := markdown.FenceMarker(open)
	closeChar, closeCount, closeOK := markdown.FenceMarker(closeLine)
	if !openOK || !closeOK || openChar != closeChar || closeCount < openCount {
		return nil
	}
	inner := lines[1 : len(lines)-1]
	if len(inner) >= 2 {
		mid := len(inner) / 2
		return []string{
			open + strings.Join(inner[:mid], "") + closeLine,
			open + strings.Join(inner[mid:], "") + closeLine,
		}
	}
	prefix, suffix := splitFinalReplyUnitRunes(inner[0], formulas...)
	if prefix == "" || suffix == "" {
		return nil
	}
	return []string{
		open + prefix + closeLine,
		open + suffix + closeLine,
	}
}

func splitPreservingDoubleNewlines(text string) []string {
	if !strings.Contains(text, "\n\n") {
		return nil
	}
	parts := make([]string, 0, 8)
	start := 0
	for start < len(text) {
		idx := strings.Index(text[start:], "\n\n")
		if idx < 0 {
			parts = append(parts, text[start:])
			break
		}
		end := start + idx + 2
		parts = append(parts, text[start:end])
		start = end
	}
	if len(parts) <= 1 {
		return nil
	}
	return parts
}

func splitPreservingLines(text string) []string {
	if !strings.Contains(text, "\n") {
		return nil
	}
	parts := strings.SplitAfter(text, "\n")
	// SplitAfter adds an empty trailing unit for a final newline. That is not
	// a smaller first unit and would make overflow splitting repeat forever.
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) <= 1 {
		return nil
	}
	return parts
}

func splitFinalReplyUnitRunes(text string, formulas ...finalMathFormula) (string, string) {
	if utf8.RuneCountInString(text) < 2 {
		return "", ""
	}
	target := utf8.RuneCountInString(text) / 2
	if target <= 0 {
		return "", ""
	}
	index := 0
	count := 0
	for index < len(text) && count < target {
		_, size := utf8.DecodeRuneInString(text[index:])
		index += size
		count++
	}
	index = finalMathSafeSplit(text, index, formulas...)
	if index <= 0 || index >= len(text) {
		return "", ""
	}
	return text[:index], text[index:]
}
