package handler

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Inbound translation for chat quote-replies (DEMO1-1104).
//
// A reply typed in Feishu becomes an issue comment that agents act on. It is
// translated into the main language of the issue's project, in an academic,
// concise register, and the member's original is kept under the translation
// so nothing is lost if the translation is imperfect. Accuracy guards: every
// link, inline code span and number of the original must survive, or the
// original is posted as-is. Any failure posts the original.

// ChannelTextGenerator is satisfied by pkg/llm.Client.
type ChannelTextGenerator interface {
	Enabled() bool
	GenerateText(ctx context.Context, model, systemPrompt, userPrompt string) (string, error)
}

const inboundTranslationSystemPrompt = `You translate a message that a project owner sent from their phone to the AI agents working on their project.
Translate it into %s, in an academic and concise register.
Accuracy comes first: keep every requirement, constraint, question, name, number, path, command, code span and link, with the same meaning. Do not add, drop, soften or strengthen anything; do not answer the message. Where the original is ambiguous, keep the ambiguity.
Write every number with the same digits. Copy links and text in backticks unchanged.
Output only the translation.`

const inboundTranslationTimeout = 40 * time.Second

var (
	htmlComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	inboundURL     = regexp.MustCompile(`https?://[^\s)\]>]+`)
	inboundCode    = regexp.MustCompile("`[^`\n]+`")
	inboundNumbers = regexp.MustCompile(`\d+(?:[.,:]\d+)*`)
)

// dominantLanguage classifies text as "Chinese" or "English" by the share of
// CJK characters among letters; "" when there is too little text to tell.
func dominantLanguage(text string) string {
	text = htmlComment.ReplaceAllString(text, " ")
	text = inboundURL.ReplaceAllString(text, " ")
	text = inboundCode.ReplaceAllString(text, " ")
	var cjk, latin int
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			cjk++
		case r < unicode.MaxASCII && unicode.IsLetter(r):
			latin++
		}
	}
	// One Han character carries roughly as much as a short English word.
	if cjk == 0 && latin < 3 {
		return ""
	}
	if float64(cjk)*3 >= float64(latin) {
		return "Chinese"
	}
	return "English"
}

// translationPreserved reports whether every link, code span and number of
// the original appears in the translation.
func translationPreserved(original, translated string) bool {
	for _, re := range []*regexp.Regexp{inboundURL, inboundCode} {
		for _, s := range re.FindAllString(original, -1) {
			if !strings.Contains(translated, s) {
				return false
			}
		}
	}
	strip := func(s string) string {
		return inboundCode.ReplaceAllString(inboundURL.ReplaceAllString(s, " "), " ")
	}
	have := map[string]bool{}
	for _, n := range inboundNumbers.FindAllString(strip(translated), -1) {
		have[n] = true
	}
	for _, n := range inboundNumbers.FindAllString(strip(original), -1) {
		if !have[n] {
			return false
		}
	}
	return true
}

// translateInbound returns the translation and true, or "" and false when no
// translation is needed or it cannot be trusted.
func translateInbound(ctx context.Context, gen ChannelTextGenerator, model, text, target string) (string, bool, string) {
	if gen == nil || !gen.Enabled() || target == "" || strings.TrimSpace(text) == "" {
		return "", false, "disabled"
	}
	source := dominantLanguage(text)
	if source == "" || source == target {
		return "", false, "same language"
	}
	tctx, cancel := context.WithTimeout(ctx, inboundTranslationTimeout)
	defer cancel()
	out, err := gen.GenerateText(tctx, model, fmt.Sprintf(inboundTranslationSystemPrompt, target), text)
	out = strings.TrimSpace(out)
	if err != nil {
		return "", false, "error: " + err.Error()
	}
	if out == "" {
		return "", false, "empty"
	}
	if !translationPreserved(text, out) {
		return "", false, "changed a link, code span or number"
	}
	return out, true, ""
}

// formatTranslatedReply keeps the member's own words under the translation.
func formatTranslatedReply(translated, original, source string) string {
	var b strings.Builder
	b.WriteString(translated)
	fmt.Fprintf(&b, "\n\n<sub>Translated from %s by the Feishu relay. Original:</sub>\n", source)
	for _, line := range strings.Split(strings.TrimSpace(original), "\n") {
		b.WriteString("> " + line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
