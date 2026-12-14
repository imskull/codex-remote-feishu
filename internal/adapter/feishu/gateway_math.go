package feishu

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"github.com/kxn/codex-remote-feishu/internal/mathimage"
)

const finalMathCacheLimit = 256

type finalMathAsset struct {
	Key           string
	Width, Height int
}

func finalMathImageAsset(key string, width, height int) finalMathAsset {
	w, h := float64(width)/2, float64(height)/2
	scale := math.Min(1, math.Min(580/w, 999/h))
	return finalMathAsset{Key: key, Width: max(1, min(580, int(math.Ceil(w*scale)))), Height: max(1, min(999, int(math.Ceil(h*scale))))}
}

type finalMathCacheKey struct {
	Source  string
	Display bool
}

// prepareFinalMath batches across overflow cards and keeps all I/O in delivery,
// outside projector/application locks. A failed formula never blocks its reply.
func (g *LiveGateway) prepareFinalMath(ctx context.Context, operations []Operation) map[finalMathCacheKey]finalMathAsset {
	keys := make(map[finalMathCacheKey]finalMathAsset)
	var pending []mathimage.Formula
	seen := make(map[finalMathCacheKey]bool)
	for _, op := range operations {
		if op.Kind != OperationSendCard && op.Kind != OperationUpdateCard {
			continue
		}
		for _, formula := range op.finalMath {
			key := finalMathCacheKey{formula.Source, formula.Display}
			if seen[key] {
				continue
			}
			seen[key] = true
			g.mathMu.Lock()
			cached := g.mathCache[key]
			g.mathMu.Unlock()
			if cached.Key != "" {
				keys[key] = cached
				continue
			}
			if len(pending) < finalMathLimit {
				pending = append(pending, mathimage.Formula{Source: formula.Source, Display: formula.Display})
			}
		}
	}
	if len(pending) == 0 {
		return keys
	}
	workCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	results := g.renderMathFn(workCtx, pending)
	for i, formula := range pending {
		if i >= len(results) || results[i].Err != nil || len(results[i].PNG) == 0 {
			log.Printf("feishu math fallback: gateway=%s category=render", g.config.GatewayID)
			continue
		}
		config, err := png.DecodeConfig(bytes.NewReader(results[i].PNG))
		if err != nil || config.Width <= 0 || config.Height <= 0 {
			log.Printf("feishu math fallback: gateway=%s category=dimensions", g.config.GatewayID)
			continue
		}
		imageKey, err := g.uploadImageBytesFn(workCtx, results[i].PNG)
		if err != nil || !validFinalMathImageKey(imageKey) {
			log.Printf("feishu math fallback: gateway=%s category=upload", g.config.GatewayID)
			continue
		}
		key := finalMathCacheKey{formula.Source, formula.Display}
		asset := finalMathImageAsset(imageKey, config.Width, config.Height)
		keys[key] = asset
		g.mathMu.Lock()
		if g.mathCache == nil {
			g.mathCache = make(map[finalMathCacheKey]finalMathAsset)
		}
		if _, exists := g.mathCache[key]; !exists {
			if len(g.mathCacheOrder) >= finalMathCacheLimit {
				delete(g.mathCache, g.mathCacheOrder[0])
				g.mathCacheOrder = g.mathCacheOrder[1:]
			}
			g.mathCacheOrder = append(g.mathCacheOrder, key)
		}
		g.mathCache[key] = asset
		g.mathMu.Unlock()
	}
	return keys
}

func validFinalMathImageKey(key string) bool {
	if key == "" || len(key) > 200 {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Native images can only split plain text directly in top-level paragraphs.
// Every resulting text fragment must remain a paragraph when parsed on its own:
// moving punctuation to a component boundary must not create a list or heading.
func nativeMathPositions(source string, formulas []finalMathFormula) map[int]bool {
	parser := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
	doc := parser.Parse(text.NewReader([]byte(source)))
	safe := make(map[int]bool)
	type candidate struct{ start, end int }
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		paragraph, ok := node.(*ast.Paragraph)
		if !ok || paragraph.Lines().Len() == 0 {
			continue
		}
		lines := paragraph.Lines()
		paragraphStart, paragraphEnd := lines.At(0).Start, lines.At(lines.Len()-1).Stop
		var candidates []candidate
		for _, formula := range formulas {
			for offset := paragraphStart; offset < paragraphEnd; {
				relative := strings.Index(source[offset:paragraphEnd], formula.Token)
				if relative < 0 {
					break
				}
				start := offset + relative
				for child := paragraph.FirstChild(); child != nil; child = child.NextSibling() {
					leaf, ok := child.(*ast.Text)
					if ok && start >= leaf.Segment.Start && start < leaf.Segment.Stop {
						candidates = append(candidates, candidate{start, start + len(formula.Token)})
						break
					}
				}
				offset = start + len(formula.Token)
			}
		}
		if len(candidates) == 0 {
			continue
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].start < candidates[j].start })
		offset, end := paragraphStart, paragraphEnd
		valid := true
		// Include the suffix after the final candidate in the same validation loop.
		fragments := append(append([]candidate(nil), candidates...), candidate{end, end})
		for _, part := range fragments {
			fragment := strings.Trim(source[offset:part.start], "\r\n")
			if strings.TrimSpace(fragment) != "" {
				parsed := parser.Parse(text.NewReader([]byte(fragment)))
				first := parsed.FirstChild()
				if first == nil || first.Kind() != ast.KindParagraph || first.NextSibling() != nil {
					valid = false
					break
				}
			}
			offset = part.end
		}
		if valid {
			for _, part := range candidates {
				safe[part.start] = true
			}
		}
	}
	return safe
}

func resolveFinalMathDocument(doc *cardDocument, formulas []finalMathFormula, keys map[finalMathCacheKey]finalMathAsset) *cardDocument {
	if doc == nil || len(formulas) == 0 {
		return doc
	}
	copyDoc := *doc
	copyDoc.Components = nil
	for _, component := range doc.Components {
		md, ok := component.(cardMarkdownComponent)
		if !ok {
			copyDoc.Components = append(copyDoc.Components, component)
			continue
		}
		safe := nativeMathPositions(md.Content, formulas)
		source := md.Content
		var pending strings.Builder
		flush := func() {
			content := strings.Trim(pending.String(), "\r\n")
			if strings.TrimSpace(content) != "" {
				copyDoc.Components = append(copyDoc.Components, cardMarkdownComponent{Content: content})
			}
			pending.Reset()
		}
		for offset := 0; offset < len(source); {
			position, found := len(source), -1
			for i, f := range formulas {
				if pos := strings.Index(source[offset:], f.Token); pos >= 0 && offset+pos < position {
					position, found = offset+pos, i
				}
			}
			if found < 0 {
				pending.WriteString(source[offset:])
				break
			}
			pending.WriteString(source[offset:position])
			f := formulas[found]
			asset := keys[finalMathCacheKey{f.Source, f.Display}]
			if asset.Key == "" || !safe[position] {
				pending.WriteString(finalMathFallback(f))
			} else {
				flush()
				copyDoc.Components = append(copyDoc.Components, newRawCardComponent(map[string]any{
					"tag": "img", "img_key": asset.Key, "size": fmt.Sprintf("%dpx %dpx", asset.Width, asset.Height),
					"scale_type": "crop_center", "alt": map[string]any{"tag": "plain_text", "content": "Equation"},
					"preview": true, "margin": "0px",
				}))
			}
			offset = position + len(f.Token)
		}
		flush()
	}
	return &copyDoc
}
