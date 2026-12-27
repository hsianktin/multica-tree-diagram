package main

import (
	"regexp"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

// Byte offsets refer to the displayed text, after math conversion. Split
// styles only after wrapping so a long highlighted phrase keeps its color.
type tuiSpan struct {
	start, end int
	style      tcell.Style
}
type tuiReadLine struct {
	text  string
	base  tcell.Style
	spans []tuiSpan
}

var (
	tuiHeading = regexp.MustCompile(`^#{1,6}\s`)
	tuiList    = regexp.MustCompile(`^(?:[-*+]|[0-9]+\.)\s`)
	tuiInline  = regexp.MustCompile("`+[^`]+`+|" + `\*\*[^*]+\*\*|__[^_]+__|\*[^*]+\*|\[[^\]]+\]\([^)]+\)|` + tuiMathPattern)
)

func tuiReadLines(src string, width int) []tuiReadLine {
	var out []tuiReadLine
	fence, display := "", ""
	plain := tcell.StyleDefault
	accent := plain.Bold(true).Foreground(tcell.ColorTeal)
	code := plain.Foreground(tcell.ColorOlive)
	math := plain.Foreground(tcell.ColorAqua)
	for raw := range strings.SplitSeq(src, "\n") {
		trim := strings.TrimSpace(raw)
		base := plain
		var spans []tuiSpan
		switch {
		case fence != "":
			base = code
			if strings.HasPrefix(trim, fence) && strings.Trim(trim, fence[:1]) == "" {
				fence = ""
			}
		case strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~"):
			fence = trim[:len(trim)-len(strings.TrimLeft(trim, trim[:1]))]
			base = code
		case display != "":
			base = math
			if trim == display {
				display = ""
			} else {
				raw = tuiMath(raw)
			}
		case trim == "$$" || trim == `\[`:
			display = "$$"
			if trim != display {
				display = `\]`
			}
			base = math
		default:
			switch {
			case tuiHeading.MatchString(trim), strings.HasPrefix(trim, "▶"), trim == "Linked issue", trim == "Node conversation", trim == "Discussion", trim == "Issue":
				base = accent
			case strings.HasPrefix(trim, ">"):
				base = plain.Italic(true).Foreground(tcell.ColorLightSkyBlue)
			case tuiList.MatchString(trim):
				base = plain.Foreground(tcell.ColorLightSkyBlue)
			}
			var b strings.Builder
			last := 0
			for _, loc := range tuiInline.FindAllStringIndex(raw, -1) {
				token := raw[loc[0]:loc[1]]
				style := base.Bold(true)
				switch token[0] {
				case '`':
					style = code
				case '[':
					style = base.Underline(true)
				case '*':
					if !strings.HasPrefix(token, "**") {
						style = base.Italic(true)
					}
				case '$', '\\':
					if loc[0] > 0 && raw[loc[0]-1] == '\\' {
						continue
					}
					style = math
					token = tuiFormula(token)
				}
				b.WriteString(raw[last:loc[0]])
				start := b.Len()
				b.WriteString(token)
				spans = append(spans, tuiSpan{start, b.Len(), style})
				last = loc[1]
			}
			if last != 0 {
				b.WriteString(raw[last:])
				raw = b.String()
			}
		}
		pos := 0
		for _, text := range tuiWrap(raw, width) {
			line := tuiReadLine{text: text}
			end := pos + len(text)
			for len(spans) > 0 && spans[0].start < end {
				span := spans[0]
				line.spans = append(line.spans, tuiSpan{max(0, span.start-pos), min(end, span.end) - pos, span.style})
				if span.end > end {
					break
				}
				spans = spans[1:]
			}
			line.base = base
			out = append(out, line)
			pos = end
		}
	}
	return out
}

func tuiDrawReader(s tcell.Screen, lines []tuiReadLine, width, size int, offset, limit *int, follow bool) {
	*limit = max(0, len(lines)-size)
	if follow {
		*offset = *limit
	}
	*offset = max(0, min(*offset, *limit))
	for i, line := range lines[*offset:min(len(lines), *offset+size)] {
		x, last := 1, 0
		put := func(end int, st tcell.Style) {
			part := line.text[last:end]
			tuiText(s, x, i+3, width-1-x, part, st)
			x += uniseg.StringWidth(part)
			last = end
		}
		for _, span := range line.spans {
			put(span.start, line.base)
			put(span.end, span.style)
		}
		put(len(line.text), line.base)
	}
}

// Each response owns its layout. Paging only paints visible lines, and
// resizing or receiving new data invalidates the cached wrapping.
type tuiReaderCache struct {
	width    int
	lines    []tuiReadLine
	sections []int
}
