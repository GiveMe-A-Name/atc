package hooks

import (
	"strings"
	"unicode"
)

var stopWords = map[string]bool{
	"please": true, "help": true, "me": true, "can": true, "you": true,
	"could": true, "would": true, "want": true, "to": true, "the": true,
	"a": true, "an": true, "in": true, "on": true, "for": true, "of": true,
	"and": true, "with": true, "this": true, "that": true, "is": true,
	"are": true, "be": true, "it": true, "i": true, "we": true, "my": true,
	"our": true, "just": true, "now": true, "need": true, "make": true,
}

// SlugFromPrompt turns an initial user prompt (English or Chinese/mixed) into a compact,
// readable task title (<=22 display columns) without blocking on an LLM call.
func SlugFromPrompt(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return ""
	}
	// Take first line only.
	if idx := strings.IndexAny(prompt, "\r\n"); idx >= 0 {
		prompt = strings.TrimSpace(prompt[:idx])
	}
	// Strip leading slash commands like "/plan " or common polite Chinese prefixes.
	for _, prefix := range []string{
		"帮我", "请帮我", "麻烦帮我", "请你", "请", "我想让你", "我希望你", "我希望", "我想", "能不能", "可以",
	} {
		if strings.HasPrefix(prompt, prefix) {
			prompt = strings.TrimSpace(strings.TrimPrefix(prompt, prefix))
		}
	}

	// Check if predominantly CJK.
	cjkCount := 0
	for _, r := range prompt {
		if unicode.Is(unicode.Han, r) {
			cjkCount++
		}
	}
	if cjkCount >= 2 {
		// Clean punctuation and truncate cleanly to ~10 CJK-equivalent units.
		var out []rune
		width := 0
		for _, r := range prompt {
			if strings.ContainsRune("，。！？；：、（）()[]{}《》\"'`,.!?;:/\\", r) {
				if len(out) > 0 && width >= 8 {
					break
				}
				continue
			}
			w := 1
			if unicode.Is(unicode.Han, r) {
				w = 2
			}
			if width+w > 18 {
				break
			}
			out = append(out, r)
			width += w
		}
		res := strings.TrimSpace(string(out))
		if res != "" {
			return res
		}
	}

	// ASCII / English slug: extract up to 3 meaningful tokens joined by '-'.
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		tok := strings.ToLower(string(cur))
		cur = cur[:0]
		if len(tok) <= 1 || stopWords[tok] {
			return
		}
		tokens = append(tokens, tok)
	}
	for _, r := range prompt {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()

	if len(tokens) == 0 {
		// Fallback to raw trimmed first 18 runes.
		r := []rune(prompt)
		if len(r) > 18 {
			r = r[:18]
		}
		return strings.TrimSpace(string(r))
	}
	if len(tokens) > 3 {
		tokens = tokens[:3]
	}
	slug := strings.Join(tokens, "-")
	if len(slug) > 22 {
		slug = slug[:22]
		slug = strings.TrimRight(slug, "-")
	}
	return slug
}
