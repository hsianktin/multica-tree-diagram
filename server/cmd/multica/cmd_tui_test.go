package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/multica-ai/multica/server/internal/cli"
)

func TestTUIKeysAndSelection(t *testing.T) {
	var m tuiModel
	key := func(k tcell.Key) tuiAction { return m.key(tcell.NewEventKey(k, 0, 0), 12) }
	press := func(r rune) tuiAction { return m.key(tcell.NewEventKey(tcell.KeyRune, r, 0), 12) }
	if key(tcell.KeyEnter) != tuiNone || press('w') != tuiNone {
		t.Fatal("attached from empty page")
	}
	var data tuiData
	const run = "01234567-1234-1234-1234-123456789abc"
	rows := []tuiRow{{id: "idle"}, {id: "selected", task: run}, {id: "other"}}
	data.pages[tuiAgents].rows = rows
	m.update(data)
	if press('w') != tuiNone {
		t.Fatal("attached to idle agent")
	}
	key(tcell.KeyDown)
	if key(tcell.KeyEnter) != tuiAttach || press('w') != tuiWatch {
		t.Fatal("missing attach/watch")
	}
	key(tcell.KeyLeft)
	if m.page != m.pageOrder()[m.pageCount()-1] {
		t.Fatal("wrap left")
	}
	data.pages[tuiAgents].rows = []tuiRow{rows[2], rows[0], rows[1]}
	m.update(data)
	key(tcell.KeyTab)
	if m.page != tuiAgents || m.selected(m.page).task != run || m.cursor[0] != 2 {
		t.Fatal("lost selection on background update")
	}
	var failed tuiData
	failed.pages[tuiAgents].warning = "unavailable"
	m.update(failed)
	if press('w') != tuiNone {
		t.Fatal("stale task still actionable")
	}
	m.update(data)
	if m.selected(tuiAgents).task != run {
		t.Fatal("lost task after transient error")
	}
	press('?')
	if press('w') != tuiNone || key(tcell.KeyEnter) != tuiNone {
		t.Fatal("action while help open")
	}
	key(tcell.KeyEscape)
	if m.help {
		t.Fatal("help did not close")
	}
	data.pages[tuiAgents].rows = rows[:1]
	m.update(data)
	if m.cursor[0] != 0 || key(tcell.KeyEnter) != tuiNone {
		t.Fatal("removed selection still actionable")
	}
	for i := 0; i < m.pageCount(); i++ {
		press(rune('1' + i))
		if m.page != i {
			t.Fatal("page", i)
		}
	}
	if press('r') != tuiRefresh || press('q') != tuiQuit || key(tcell.KeyCtrlC) != tuiQuit {
		t.Fatal("global keys")
	}
}

func TestTUIAttachScope(t *testing.T) {
	c := cli.NewAPIClient("https://test.invalid", "selected", "ignored")
	want := []string{"task", "attach", "id", "--workspace-id", "selected", "--server-url", c.BaseURL, "--profile", "lab"}
	for _, watch := range []bool{false, true} {
		if watch {
			want = append(want, "--read-only")
		}
		if got := tuiAttachArgs(c, "lab", "id", watch); !slices.Equal(got, want) {
			t.Fatalf("attach argv = %v", got)
		}
	}
}

func TestTUIRender(t *testing.T) {
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Fini()
	var m tuiModel
	check := func(w, h int, want string) {
		t.Helper()
		s.SetSize(w, h)
		m.draw(s)
		var buf strings.Builder
		for y := 0; y < h; y++ {
			for x := 0; x < w; {
				text, _, width := s.Get(x, y)
				buf.WriteString(text)
				x += max(1, width)
			}
		}
		if !strings.Contains(buf.String(), want) || strings.ContainsAny(buf.String(), "\x1b\n") {
			t.Fatalf("want %q on screen %q", want, buf.String())
		}
	}
	check(20, 5, "Resize")
	check(40, 10, "Loading")
	m.update(tuiData{})
	check(80, 24, "No agents")
	m.pages[0].warning = "unavailable"
	check(64, 12, "retry")
	m.pages[0].rows = []tuiRow{{label: "重试\n\x1b", summary: strings.Repeat("界", 100)}}
	check(48, 11, "重试")
	m.help = true
	check(80, 24, "Keyboard help")
}
