package main

import (
	"strings"

	"github.com/gdamore/tcell/v2"
)

type tuiVertex struct {
	node                tuiNode
	parent, first, last int
	depth, y            int
}

func tuiNeighbor(rows []tuiRow, index int, key tcell.Key) int {
	v := rows[index].graph
	switch key {
	case tcell.KeyLeft:
		if v.parent >= 0 {
			return v.parent
		}
	case tcell.KeyRight:
		if v.first >= 0 {
			return v.first
		}
	case tcell.KeyUp, tcell.KeyDown:
		step := 1
		if key == tcell.KeyUp {
			step = -1
		}
		for i := index + step; i >= 0 && i < len(rows); i += step {
			if rows[i].graph.parent == v.parent {
				return i
			}
		}
	}
	return index
}

func drawTUIGraph(s tcell.Screen, rows []tuiRow, index, w, h int, accent, selected, warn tcell.Style) {
	focus := rows[index].graph
	cols := min(5, max(2, (w-2)/24))
	stride := (w - 2) / cols
	box := stride - 3
	left := max(0, focus.depth-cols/2)
	top := max(0, focus.y-(h-tuiChrome)/2)
	visible := func(y int) bool { return y >= 3 && y < h-5 }
	plain := tcell.StyleDefault
	edge := plain.Foreground(tcell.ColorTeal)
	// Draw the vertical buses first, clipped to the current viewport.
	for _, r := range rows {
		v := r.graph
		if v.first < 0 || v.depth < left || v.depth >= left+cols-1 {
			continue
		}
		x := 1 + (v.depth-left)*stride + box
		first := 3 + rows[v.first].graph.y - top
		last := 3 + rows[v.last].graph.y - top
		for y := max(3, first); y <= min(last, h-6); y++ {
			glyph := "│"
			if y == first {
				glyph = "┌"
			} else if y == last {
				glyph = "└"
			}
			if y == 3+v.y-top {
				glyph = "┤"
				if first == last {
					glyph = "─"
				}
				s.PutStrStyled(x, y, "─", edge)
			}
			s.PutStrStyled(x+1, y, glyph, edge)
		}
	}
	for i, r := range rows {
		v := r.graph
		y := 3 + v.y - top
		if v.depth < left || v.depth >= left+cols || !visible(y) {
			continue
		}
		x := 1 + (v.depth-left)*stride
		if v.parent >= 0 {
			if v.depth == left {
				s.PutStrStyled(0, y, "‹", edge)
			} else {
				p := rows[v.parent].graph
				s.PutStrStyled(x-1, y, "─", edge)
				if p.first != i && p.last != i {
					glyph := "├"
					if p.y == v.y {
						glyph = "┼"
					}
					s.PutStrStyled(x-2, y, glyph, edge)
				}
			}
		}
		if v.first >= 0 && v.depth == left+cols-1 {
			s.PutStrStyled(x+box, y, "─›", edge)
		}
		style := plain
		title := r.summary
		if v.node.Front {
			title = "● " + title
			style = accent
		}
		if r.status == "blocked" || r.status == "refuted" {
			style = warn
		}
		if i == index {
			style = selected
		}
		s.PutStrStyled(x, y, "["+strings.Repeat(" ", box-2)+"]", style)
		tuiText(s, x+1, y, box-2, title, style)
	}
}
