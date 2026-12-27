package service

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	maxMainReplyInputBytes = 512 << 10
	maxMainReplyBytes      = 64 << 10
	maxMainReplyCardBytes  = 16 << 10
	maxMainReplyCardsBytes = 32 << 10
)

type replyCardSpan struct{ start, end int }

// Wrap the Markdown parser's fence continuation to capture only explicitly
// closed cards, including those in a list or blockquote.
type replyCardParser struct {
	parser.BlockParser
	cards []replyCardSpan
}

func (p *replyCardParser) Continue(node ast.Node, reader text.Reader, ctx parser.Context) parser.State {
	_, line := reader.PeekLine()
	state := p.BlockParser.Continue(node, reader, ctx)
	if state == parser.Close {
		fence := node.(*ast.FencedCodeBlock)
		if fence.Info != nil {
			info := strings.Fields(string(fence.Info.Segment.Value(reader.Source())))
			if len(info) > 0 && (info[0] == "viz" || info[0] == "svg") {
				end := line.Stop
				source := reader.Source()
				for end > line.Start && (source[end-1] == '\n' || source[end-1] == '\r') {
					end--
				}
				p.cards = append(p.cards, replyCardSpan{node.Pos(), end})
			}
		}
	}
	return state
}

func mainAgentReply(output string, issueID, taskID pgtype.UUID) string {
	if len(output) > maxMainReplyInputBytes {
		return oversizedFallbackCommentNotice
	}
	body := redact.Text(strings.TrimSpace(output))
	cards := &replyCardParser{BlockParser: parser.NewFencedCodeBlockParser()}
	// Run before the standard fence parser, whose priority is 700.
	markdown := goldmark.New(goldmark.WithParserOptions(parser.WithBlockParsers(util.Prioritized(cards, 699))))
	markdown.Parser().Parse(text.NewReader([]byte(body)))

	var reply strings.Builder
	var cursor, proseRunes, cardBytes int
	for _, card := range cards.cards {
		prose := body[cursor:card.start]
		proseRunes += utf8.RuneCountInString(prose)
		reply.WriteString(prose)
		size := card.end - card.start
		if size > maxMainReplyCardBytes || cardBytes+size > maxMainReplyCardsBytes {
			fmt.Fprintf(&reply, "[Figure omitted due to size. View full run output](mention://run/%s/%s)", issueID, taskID)
		} else {
			reply.WriteString(body[card.start:card.end])
			cardBytes += size
		}
		cursor = card.end
	}
	prose := body[cursor:]
	reply.WriteString(prose)
	if proseRunes+utf8.RuneCountInString(prose) > maxSynthesizedFallbackCommentRunes || reply.Len() > maxMainReplyBytes {
		return oversizedFallbackCommentNotice
	}
	return reply.String()
}
