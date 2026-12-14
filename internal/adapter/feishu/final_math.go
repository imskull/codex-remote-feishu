package feishu

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kxn/codex-remote-feishu/internal/core/markdown"
)

const (
	finalMathLimit       = 64
	finalMathSourceLimit = 8 * 1024
	finalMathTokenEnd    = "_ENDMATH"
)

// finalMathFormula preserves the source separately from the transport marker.
// Only final-reply projection creates these; system Markdown is never scanned.
type finalMathFormula struct {
	Token   string
	Raw     string
	Source  string
	Display bool
}

func protectFinalMath(source string) (string, []finalMathFormula) {
	digest := sha256.Sum256([]byte(source))
	prefix := fmt.Sprintf("CRFMATH_%x_", digest[:8])
	for strings.Contains(source, prefix) {
		prefix += "X"
	}
	var formulas []finalMathFormula
	var out strings.Builder
	for _, segment := range markdown.SplitFenceSegments(source) {
		if segment.Fenced {
			out.WriteString(segment.Text)
			continue
		}
		text := segment.Text
		for i := 0; i < len(text); {
			if strings.HasPrefix(text[i:], "https://") || strings.HasPrefix(text[i:], "http://") {
				end := i
				for end < len(text) {
					r, size := utf8.DecodeRuneInString(text[end:])
					if unicode.IsSpace(r) {
						break
					}
					end += size
				}
				out.WriteString(text[i:end])
				i = end
				continue
			}
			if text[i] == '`' {
				run := markdown.ConsecutiveByteRun(text, i, '`')
				close := markdown.ClosingBacktickRun(text, i+run, run)
				if close < 0 {
					out.WriteString(text[i:])
					break
				}
				out.WriteString(text[i : close+run])
				i = close + run
				continue
			}
			if text[i] == '[' || (text[i] == '!' && i+1 < len(text) && text[i+1] == '[') {
				start := i
				if text[i] == '!' {
					start++
				}
				if end, _, _, ok := markdown.ParseMarkdownLinkAt(text, start); ok {
					out.WriteString(text[i:end])
					i = end
					continue
				}
			}
			end, formula, ok := parseFinalMathAt(text, i)
			if ok && len(formulas) < finalMathLimit && len(formula.Source) <= finalMathSourceLimit {
				formula.Token = fmt.Sprintf("%s%d%s", prefix, len(formulas), finalMathTokenEnd)
				formulas = append(formulas, formula)
				out.WriteString(formula.Token)
				i = end
				continue
			}
			if ok {
				out.WriteString(text[i:end])
				i = end
				continue
			}
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String(), formulas
}

func parseFinalMathAt(text string, start int) (int, finalMathFormula, bool) {
	var formula finalMathFormula
	if finalMathEscaped(text, start) {
		return 0, formula, false
	}
	open, close := "", ""
	for _, pair := range [][2]string{{"$$", "$$"}, {`\[`, `\]`}, {`\(`, `\)`}, {"$", "$"}} {
		if strings.HasPrefix(text[start:], pair[0]) {
			open, close = pair[0], pair[1]
			break
		}
	}
	if open == "" {
		return 0, formula, false
	}
	innerStart := start + len(open)
	if innerStart >= len(text) {
		return 0, formula, false
	}
	first, _ := utf8.DecodeRuneInString(text[innerStart:])
	if open == "$" && (unicode.IsSpace(first) || (start > 0 && text[start-1] == '$')) {
		return 0, formula, false
	}
	for pos := innerStart; pos < len(text); pos++ {
		if open == "$" && text[pos] == '\n' {
			break
		}
		if !strings.HasPrefix(text[pos:], close) || finalMathEscaped(text, pos) {
			continue
		}
		end := pos + len(close)
		if open == "$" {
			previous, _ := utf8.DecodeLastRuneInString(text[innerStart:pos])
			if unicode.IsSpace(previous) || (end < len(text) && (text[end] >= '0' && text[end] <= '9' || text[end] == '$')) {
				return 0, formula, false
			}
		}
		inner := text[innerStart:pos]
		if strings.TrimSpace(inner) == "" {
			return 0, formula, false
		}
		return end, finalMathFormula{Raw: text[start:end], Source: inner, Display: open == "$$" || open == `\[`}, true
	}
	return 0, formula, false
}

func finalMathEscaped(text string, pos int) bool {
	count := 0
	for pos > 0 && text[pos-1] == '\\' {
		count++
		pos--
	}
	return count%2 != 0
}

func replaceFinalMath(text string, formulas []finalMathFormula, replacement func(finalMathFormula) string) string {
	for _, formula := range formulas {
		text = strings.ReplaceAll(text, formula.Token, replacement(formula))
	}
	return text
}

func finalMathFallback(formula finalMathFormula) string { return markdownCodeSpan(formula.Raw) }

// Splitting may move a marker, but must never divide a formula between cards.
func finalMathSafeSplit(text string, index int, formulas ...finalMathFormula) int {
	for _, formula := range formulas {
		start := strings.Index(text, formula.Token)
		if start < 0 || index <= start || index >= start+len(formula.Token) {
			continue
		}
		if start > 0 {
			return start
		}
		return start + len(formula.Token)
	}
	return index
}
