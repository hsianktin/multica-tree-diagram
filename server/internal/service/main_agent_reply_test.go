package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
)

func TestMainAgentReplyBudgets(t *testing.T) {
	issue := util.MustParseUUID("02b00000-0000-7000-8000-00000000000a")
	task := util.MustParseUUID("02b00000-0000-7000-8000-00000000000b")
	link := "[Figure omitted due to size. View full run output](mention://run/" + issue.String() + "/" + task.String() + ")"
	swimlane := "```viz\n<v-tracks>\n" + strings.Repeat(`<v-track label="进度" spans="0.1-0.5"></v-track>`+"\n", 60) + "</v-tracks>\n```"
	large := "~~~~svg\r\n<svg><!--" + strings.Repeat("图", 6000) + "--></svg>\r\n~~~~"
	threeCards := "Overview\n\n" + strings.Join([]string{swimlane, swimlane, swimlane}, "\n\n")
	if len([]rune(threeCards)) <= maxSynthesizedFallbackCommentRunes {
		t.Fatal("fixture must exceed the original character limit")
	}
	half := "```viz\n" + strings.Repeat("x", maxMainReplyCardBytes-128) + "\n```"
	small := "```svg\n<svg/>\n```"
	for _, tc := range []struct {
		name, input, want string
	}{
		{"three swimlanes", threeCards, threeCards},
		{"single oversized card", "Before\n\n" + large + "\n\n" + swimlane + "\n\nAfter", "Before\n\n" + link + "\n\n" + swimlane + "\n\nAfter"},
		{"aggregate allows a later smaller card", strings.Join([]string{half, half, half, small}, "\n\n"), strings.Join([]string{half, half, link, small}, "\n\n")},
		{"unclosed card", "~~~~svg\n" + strings.Repeat("图", 8001), oversizedFallbackCommentNotice},
		{"four backticks require a matching closer", "````viz\n" + strings.Repeat("x", 9000) + "\n```", oversizedFallbackCommentNotice},
		{"code inside other fence", "````md\n" + swimlane + "\n" + swimlane + "\n" + swimlane + "\n````", oversizedFallbackCommentNotice},
		{"indented code", "Intro\n\n    " + strings.ReplaceAll(large, "\n", "\n    "), "Intro\n\n    " + strings.ReplaceAll(large, "\n", "\n    ")},
		{"nested card", "Intro\n\n> " + strings.ReplaceAll(large, "\n", "\n> ") + "\n\nAfter", "Intro\n\n> " + link + "\n\nAfter"},
		{"unicode prose at cap", strings.Repeat("文", 7998) + "\n\n" + swimlane, strings.Repeat("文", 7998) + "\n\n" + swimlane},
		{"prose over cap", strings.Repeat("文", 8001), oversizedFallbackCommentNotice},
		{"input hard cap", "```viz\n" + strings.Repeat("x", maxMainReplyInputBytes) + "\n```", oversizedFallbackCommentNotice},
		{"reply hard cap", strings.Repeat("😀", 7970) + "\n\n" + half + "\n\n" + half + "\n\n" + strings.Repeat(small+"\n", 24), oversizedFallbackCommentNotice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mainAgentReply(tc.input, issue, task)
			if got != tc.want {
				t.Fatalf("output mismatch\ngot (%d bytes): %.250s\nwant (%d bytes): %.250s", len(got), got, len(tc.want), tc.want)
			}
		})
	}
}
