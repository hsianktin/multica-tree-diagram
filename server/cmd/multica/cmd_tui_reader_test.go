package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestTUIReadMath(t *testing.T) {
	for src, want := range map[string]string{
		`$\alpha_{12} + x^2 \leq \Delta$ and \(\pi\)`: "α₁₂ + x² ≤ Δ and π",
		`$$\sum_{i=0} x_i$$`:                          "∑ᵢ₌₀ xᵢ",
		`\[\nabla u \to \infty\]`:                     "∇ u → ∞",
		"$$\n\\beta^n\n$$":                            "$$\nβⁿ\n$$",
		`$\unknown{\alpha}$`:                          `$\unknown{\alpha}$`,
		`$5 and $10, \$12, $unfinished`:               `$5 and $10, \$12, $unfinished`,
		"`$x^2$` $x^2$":                               "`$x^2$` x²",
		"```tex\n$x^2$\n```\n$x^2$":                   "```tex\n$x^2$\n```\nx²",
	} {
		var lines []string
		for _, l := range tuiReadLines(src, 80) {
			lines = append(lines, l.text)
		}
		if got := strings.Join(lines, "\n"); got != want {
			t.Errorf("%q: got %q want %q", src, got, want)
		}
	}
}

func TestTUIReadStyles(t *testing.T) {
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Fini()
	s.SetSize(12, 12)
	lines := tuiReadLines("# Heading\n界 **abcdefghi**\n`x` [a](b)\n~~~\n$x^2$\n~~~", 10)
	offset, limit := 0, 0
	tuiDrawReader(s, lines, 12, 8, &offset, &limit, false)
	for _, c := range []struct {
		x, y  int
		text  string
		style tcell.Style
	}{
		{1, 3, "#", tcell.StyleDefault.Bold(true).Foreground(tcell.ColorTeal)},
		{4, 4, "*", tcell.StyleDefault.Bold(true)},
		{1, 5, "f", tcell.StyleDefault.Bold(true)},
		{1, 6, "`", tcell.StyleDefault.Foreground(tcell.ColorOlive)},
		{5, 6, "[", tcell.StyleDefault.Underline(true)},
		{2, 8, "x", tcell.StyleDefault.Foreground(tcell.ColorOlive)},
	} {
		if text, style, _ := s.Get(c.x, c.y); text != c.text || style != c.style {
			t.Errorf("at %d,%d got %q %v want %q %v", c.x, c.y, text, style, c.text, c.style)
		}
	}
}

func TestTUIReadSurfaces(t *testing.T) {
	m := graphModel([]tuiNode{{ID: "a", Title: "Node"}})
	m.panel = &tuiPanel{node: tuiNode{ID: "a", Summary: "$x^2$"}, data: &tuiPanelData{issue: "$y^2$", conversation: "$z^2$"}}
	check := func(want ...string) {
		t.Helper()
		got := tuiScreenText(t, &m, 80, 24)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("missing %q in %s", w, got)
			}
		}
	}
	check("x²", "y²", "z²")
	m.panel.manager = true
	m.panel.draft = "$z^2$"
	check("z²", "$z^2$")
	m.panel = nil
	m.detail = &tuiDetail{issueID: "i", fromInbox: true, inbox: tuiInboxItem{Body: "$a^2$"}, data: &tuiDetailData{issue: "$b^2$", discussion: "$c^2$", manager: "$d^2$"}}
	check("a²", "b²", "c²", "d²")
}

func TestTUIReaderPaging(t *testing.T) {
	m := tuiModel{detail: &tuiDetail{issueID: "i"}}
	p := m.detail
	history := strings.Repeat("earlier\n", 40)
	load := func(tail string) {
		p.data = &tuiDetailData{issue: "Title", discussion: history + tail, hasComments: true}
	}
	draw := func() string { return tuiScreenText(t, &m, 60, 12) }
	press := func(r rune) { m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 12) }
	load("latest")
	if !strings.Contains(draw(), "latest") || !p.follow {
		t.Fatal("did not open latest")
	}
	press('N')
	if p.offset != p.limit-6 || p.follow {
		t.Fatal("page up should pause follow")
	}
	pos := p.offset
	load("latest\nnew")
	if strings.Contains(draw(), "latest") || p.offset != pos {
		t.Fatal("refresh lost position")
	}
	press('n')
	if p.offset != pos+6 {
		t.Fatal("wrong page down distance")
	}
	press('n')
	load("latest\nnew\nnewest")
	if !strings.Contains(draw(), "newest") || !p.follow {
		t.Fatal("did not follow on reaching end")
	}
	press('c')
	press('n')
	press('N')
	if p.draft != "nN" {
		t.Fatal("paging intercepted text")
	}
	m.detail = &tuiDetail{fromInbox: true, issueID: "i", data: &tuiDetailData{hasComments: true, discussion: history + "▶ agent\nanchor body\n" + history + "last"}}
	if got := draw(); !strings.Contains(got, "anchor body") || strings.Contains(got, "last") {
		t.Fatal(got)
	}
	m.detail = &tuiDetail{issueID: "i", data: &tuiDetailData{issue: "Description\n" + history, discussion: "No comments yet"}}
	if !strings.Contains(draw(), "Description") {
		t.Fatal("empty thread skipped description")
	}
}
