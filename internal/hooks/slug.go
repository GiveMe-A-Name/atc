package hooks

import (
	"strings"
	"unicode"
)

const maxPromptTitleRunes = 40

var nonSubstantivePrompts = map[string]bool{
	// Chinese acknowledgments, confirmations, nudges, and fillers
	"好": true, "好的": true, "好哒": true, "好滴": true, "行": true, "行的": true,
	"可以": true, "可以的": true, "没问题": true, "嗯": true, "嗯嗯": true,
	"对": true, "对的": true, "是的": true, "没错": true, "明白": true, "明白了": true,
	"知道了": true, "懂了": true, "收到": true, "谢谢": true, "感谢": true, "多谢": true,
	"辛苦": true, "辛苦了": true, "赞": true, "不错": true, "很好": true, "挺好": true,
	"挺好的": true, "太好了": true, "完美": true, "看起来不错": true, "看着不错": true,
	"继续": true, "继续做": true, "继续改": true, "接着": true, "接着做": true,
	"下一步": true, "开始": true, "开始做": true, "开始改": true, "执行": true, "动手": true,
	"跑一下": true, "试一下": true, "试试": true, "再试一次": true, "重试": true, "重新跑": true,
	"再来": true, "再来一次": true, "看看": true, "看下": true,
	"按这个来": true, "按你说的做": true, "照这个做": true, "照这个改": true,
	"就这样": true, "就这个": true, "同意": true, "确认": true, "批准": true, "通过": true,
	"直接改": true, "直接做": true, "直接来": true,
	"不对": true, "不是": true, "不是的": true, "不行": true, "取消": true, "算了": true,
	"停": true, "停下": true, "暂停": true, "等等": true, "等一下": true, "不用": true, "不需要": true, "跳过": true,
	"在吗": true, "你好": true, "您好": true, "哈喽": true, "测试": true,

	// English acknowledgments, confirmations, nudges, and fillers
	"y": true, "yes": true, "yeah": true, "yep": true, "yup": true,
	"ok": true, "okay": true, "k": true, "kk": true,
	"sure": true, "fine": true, "alright": true, "great": true, "nice": true,
	"good": true, "cool": true, "awesome": true, "perfect": true,
	"lgtm": true, "sgtm": true, "ack": true,
	"thanks": true, "thank you": true, "thx": true, "ty": true, "np": true,
	"got it": true, "understood": true, "makes sense": true,
	"sounds good": true, "looks good": true, "looks great": true, "all good": true,
	"approved": true, "approve": true, "confirm": true, "confirmed": true,
	"n": true, "no": true, "nope": true, "nah": true,
	"cancel": true, "stop": true, "wait": true, "hold on": true,
	"nevermind": true, "nvm": true, "skip": true, "pass": true,
	"continue": true, "go": true, "go ahead": true, "proceed": true,
	"do it": true, "run it": true, "next": true, "retry": true, "try again": true,
	"start": true, "yes please": true, "please continue": true,
	"go on": true, "keep going": true, "ship it": true, "merge it": true,
	"commit": true, "push": true,
	"hi": true, "hello": true, "hey": true, "ping": true, "test": true,
}

// titleFromPrompt extracts a readable session title from a substantive user prompt,
// keeping at most 40 runes and appending "..." when truncated.
// Non-substantive prompts (empty, slash commands without arguments, short confirmations/nudges,
// or bare option choices) return "" so the previous title is preserved.
func titleFromPrompt(prompt string) string {
	cleaned := cleanPromptText(prompt)
	if cleaned == "" {
		return ""
	}
	cleaned = stripLeadingSlashCommand(cleaned)
	if cleaned == "" || !isSubstantivePrompt(cleaned) {
		return ""
	}

	runes := []rune(cleaned)
	if len(runes) <= maxPromptTitleRunes {
		return cleaned
	}
	return strings.TrimRight(string(runes[:maxPromptTitleRunes]), " ") + "..."
}

func cleanPromptText(prompt string) string {
	prompt = strings.ReplaceAll(prompt, "\r\n", "\n")
	prompt = strings.ReplaceAll(prompt, "\r", "\n")
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return ""
	}

	var proseLines []string
	var fallbackLines []string
	inFence := false
	for _, rawLine := range strings.Split(prompt, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") {
			if len(proseLines) > 0 && !inFence {
				break
			}
			inFence = !inFence
			continue
		}
		if line == "" {
			continue
		}
		if inFence {
			fallbackLines = append(fallbackLines, line)
			continue
		}
		proseLines = append(proseLines, line)
	}

	lines := proseLines
	if len(lines) == 0 {
		lines = fallbackLines
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
}

func stripLeadingSlashCommand(s string) string {
	if !strings.HasPrefix(s, "/") {
		return s
	}
	tok, rest, hasSpace := strings.Cut(s, " ")
	if !isSlashCommandToken(tok) {
		return s
	}
	if !hasSpace {
		return ""
	}
	return strings.TrimSpace(rest)
}

func isSlashCommandToken(tok string) bool {
	if len(tok) < 2 || tok[0] != '/' {
		return false
	}
	for _, r := range tok[1:] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func isSubstantivePrompt(s string) bool {
	norm := normalizeForSubstanceCheck(s)
	if norm == "" {
		return false
	}
	if nonSubstantivePrompts[norm] {
		return false
	}
	if trimmed := trimTrailingChineseParticle(norm); trimmed != norm && nonSubstantivePrompts[trimmed] {
		return false
	}
	if isOptionChoice(norm) {
		return false
	}

	hasLetterOrHan := false
	hasHan := false
	meaningfulRunes := 0
	for _, r := range norm {
		if unicode.IsSpace(r) {
			continue
		}
		if unicode.Is(unicode.Han, r) {
			hasHan = true
			hasLetterOrHan = true
			meaningfulRunes++
		} else if unicode.IsLetter(r) {
			hasLetterOrHan = true
			meaningfulRunes++
		} else if unicode.IsDigit(r) {
			meaningfulRunes++
		}
	}
	if !hasLetterOrHan {
		return false
	}
	if hasHan {
		return meaningfulRunes >= 3
	}
	return meaningfulRunes >= 4
}

func normalizeForSubstanceCheck(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	return strings.Join(strings.Fields(s), " ")
}

func trimTrailingChineseParticle(s string) string {
	r := []rune(s)
	for len(r) > 1 {
		switch r[len(r)-1] {
		case '吧', '呀', '啊', '呢', '了', '嘛', '哈', '哦', '喔', '呗':
			r = r[:len(r)-1]
		default:
			return string(r)
		}
	}
	return string(r)
}

func isOptionChoice(norm string) bool {
	compact := strings.ReplaceAll(norm, " ", "")
	for _, prefix := range []string{"option", "choice", "方案", "选第", "选", "第"} {
		if rest, ok := strings.CutPrefix(compact, prefix); ok && rest != "" {
			rest = strings.TrimSuffix(rest, "个")
			if rest != "" && isShortChoiceToken(rest) {
				return true
			}
		}
	}
	return false
}

func isShortChoiceToken(s string) bool {
	r := []rune(s)
	if len(r) == 0 || len(r) > 2 {
		return false
	}
	for _, ch := range r {
		switch {
		case ch >= '0' && ch <= '9':
		case ch >= 'a' && ch <= 'd':
		case strings.ContainsRune("一二三四五六七八九十", ch):
		default:
			return false
		}
	}
	return true
}
