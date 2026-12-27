package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func graphModel(nodes []tuiNode) tuiModel {
	var m tuiModel
	m.switchProject(tuiProject{ID: "p", Mode: "research"})
	var data tuiData
	data.pages[tuiTree].rows = tuiTreeRows(nodes, nil)
	m.update(data)
	return m
}

func TestTUIGraphMovement(t *testing.T) {
	nodes := []tuiNode{{ID: "a", Parent: "root"}, {ID: "root"}, {ID: "b", Parent: "root"}, {ID: "leaf", Parent: "a"}, {ID: "cycle", Parent: "cycle"}, {ID: "orphan", Parent: "absent"}}
	m := graphModel(nodes)
	if len(m.pages[tuiTree].rows) != len(nodes) {
		t.Fatal("lost detached nodes")
	}
	for _, step := range []struct {
		k  tcell.Key
		id string
	}{
		{tcell.KeyLeft, "root"}, {tcell.KeyRight, "a"}, {tcell.KeyRight, "leaf"}, {tcell.KeyLeft, "a"},
		{tcell.KeyDown, "b"}, {tcell.KeyRight, "b"}, {tcell.KeyUp, "a"}, {tcell.KeyLeft, "root"}, {tcell.KeyDown, "orphan"},
	} {
		m.key(tcell.NewEventKey(step.k, 0, 0), 24)
		if m.page != tuiTree || m.selected(tuiTree).id != step.id {
			t.Fatalf("after %v want %s got %s", step.k, step.id, m.selected(tuiTree).id)
		}
	}
	m.update(graphModel(append([]tuiNode{{ID: "new"}}, nodes...)).tuiData)
	if m.selected(tuiTree).id != "orphan" {
		t.Fatal("selection lost")
	}
	m.key(tcell.NewEventKey(tcell.KeyTab, 0, 0), 24)
	if m.page != tuiInbox {
		t.Fatal("tab trapped in graph")
	}
}

func tuiScreenText(t *testing.T, m *tuiModel, w, h int) string {
	t.Helper()
	s := tcell.NewSimulationScreen("UTF-8")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Fini()
	s.SetSize(w, h)
	m.draw(s)
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; {
			text, _, width := s.Get(x, y)
			b.WriteString(text)
			x += max(1, width)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestTUIGraphViewport(t *testing.T) {
	nodes := []tuiNode{{ID: "r", Title: "Goal"}, {ID: "a", Title: "First", Parent: "r"}, {ID: "b", Title: "Second", Parent: "r"}}
	m := graphModel(nodes)
	screen := tuiScreenText(t, &m, 80, 24)
	for _, want := range []string{"┌─[First", "─┤", "└─[Second", "[Goal"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %s\n%s", want, screen)
		}
	}
	for i := 0; i < 80; i++ {
		nodes = append(nodes, tuiNode{ID: fmt.Sprint(i), Parent: nodes[len(nodes)-1].ID, Title: fmt.Sprintf("深度%d", i)})
	}
	m = graphModel(nodes)
	m.key(tcell.NewEventKey(tcell.KeyEnd, 0, 0), 24)
	for _, size := range [][2]int{{40, 10}, {120, 25}, {76, 14}} {
		if got := tuiScreenText(t, &m, size[0], size[1]); !strings.Contains(got, "[深度79") {
			t.Fatal(got)
		}
	}
}
