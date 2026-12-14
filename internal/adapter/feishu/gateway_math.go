package feishu

import (
	"context"
	"log"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/mathimage"
)

const finalMathCacheLimit = 256

type finalMathCacheKey struct {
	Source  string
	Display bool
}

// prepareFinalMath batches across overflow cards and keeps all I/O in delivery,
// outside projector/application locks. A failed formula never blocks its reply.
func (g *LiveGateway) prepareFinalMath(ctx context.Context, operations []Operation) map[finalMathCacheKey]string {
	keys := make(map[finalMathCacheKey]string)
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
			if cached != "" {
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
		imageKey, err := g.uploadImageBytesFn(workCtx, results[i].PNG)
		if err != nil || !validFinalMathImageKey(imageKey) {
			log.Printf("feishu math fallback: gateway=%s category=upload", g.config.GatewayID)
			continue
		}
		key := finalMathCacheKey{formula.Source, formula.Display}
		keys[key] = imageKey
		g.mathMu.Lock()
		if g.mathCache == nil {
			g.mathCache = make(map[finalMathCacheKey]string)
		}
		if _, exists := g.mathCache[key]; !exists {
			if len(g.mathCacheOrder) >= finalMathCacheLimit {
				delete(g.mathCache, g.mathCacheOrder[0])
				g.mathCacheOrder = g.mathCacheOrder[1:]
			}
			g.mathCacheOrder = append(g.mathCacheOrder, key)
		}
		g.mathCache[key] = imageKey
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

func resolveFinalMathDocument(doc *cardDocument, formulas []finalMathFormula, keys map[finalMathCacheKey]string) *cardDocument {
	if doc == nil || len(formulas) == 0 {
		return doc
	}
	copyDoc := *doc
	copyDoc.Components = append([]cardComponent(nil), doc.Components...)
	for i, component := range copyDoc.Components {
		md, ok := component.(cardMarkdownComponent)
		if !ok {
			continue
		}
		md.Content = replaceFinalMath(md.Content, formulas, func(f finalMathFormula) string {
			key := keys[finalMathCacheKey{f.Source, f.Display}]
			if key == "" {
				return finalMathFallback(f)
			}
			image := "![Equation](" + key + ")"
			if f.Display {
				return "\n\n" + image + "\n\n"
			}
			return image
		})
		copyDoc.Components[i] = md
	}
	return &copyDoc
}
