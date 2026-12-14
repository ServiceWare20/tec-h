// The layout is ported from lazygit's pkg/gui/presentation/graph (graph.go and cell.go), without its styles,
// selection highlight and cut lines, under this licence:
//
//   MIT License
//
//   Copyright (c) 2018 Jesse Duffield
//
// Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated
// documentation files (the "Software"), to deal in the Software without restriction, including without limitation
// the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and
// to permit persons to whom the Software is furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all copies or substantial portions of
// the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO
// THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF
// CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS
// IN THE SOFTWARE.

// Package graph lays out a commit graph as terminal cells; the UI colours them.
package graph

import (
	"cmp"
	"slices"
)

// Node is one commit, newest first; Parents[0] is the first parent.
type Node struct {
	Hash    string
	Parents []string
}

// Cell is one terminal cell. Lane is the line's colour index: the UI takes Lane % len(laneTokens).
type Cell struct {
	Glyph         rune
	Lane          int
	Commit, Merge bool
}

// Row holds two cells per lane (the lane's glyph, then its connector to the right).
type Row struct{ Cells []Cell }

type kind uint8

const (
	terminates kind = iota
	starts
	continues
)

// A pipe is one line through a row, from the commit fromHash to the commit toHash.
type pipe struct {
	from, to       string
	fromPos, toPos int
	kind           kind
	lane           int
}

func (p pipe) left() int  { return min(p.fromPos, p.toPos) }
func (p pipe) right() int { return max(p.fromPos, p.toPos) }

// Not valid hashes: the line into the first row, and the one out of a root commit.
const (
	startHash = "\x00start"
	emptyTree = "\x00empty"
)

// Rows lays out nodes; lanes from maxLanes on collapse into one … cell (maxLanes ≤ 0: no limit).
func Rows(nodes []Node, maxLanes int) []Row {
	if len(nodes) == 0 {
		return nil
	}
	rows := make([]Row, 0, len(nodes))
	pipes := []pipe{{from: startHash, to: nodes[0].Hash, kind: starts}}
	next := 1
	for _, n := range nodes {
		pipes = layout(pipes, n, &next)
		rows = append(rows, render(pipes, maxLanes))
	}
	return rows
}

type set []bool

func (s *set) add(i int) {
	for len(*s) <= i {
		*s = append(*s, false)
	}
	(*s)[i] = true
}

func (s set) has(i int) bool { return i < len(s) && s[i] }

// layout is lazygit's getNextPipes: the pipes of n's row, given those of the row above.
func layout(prev []pipe, n Node, next *int) []pipe {
	cur := make([]pipe, 0, len(prev))
	maxPos := -1
	for _, p := range prev {
		if p.kind != terminates && p.to != emptyTree {
			cur = append(cur, p)
			maxPos = max(maxPos, p.toPos)
		}
	}
	// a commit no line leads to starts a new lane at the far end
	pos, lane := maxPos+1, -1
	for _, p := range cur {
		if p.to == n.Hash {
			pos, lane = p.toPos, p.lane
			break
		}
	}
	if lane < 0 {
		lane = *next
		*next++
	}
	first := emptyTree
	if len(n.Parents) > 0 {
		first = n.Parents[0]
	}
	out := make([]pipe, 0, len(cur)+len(n.Parents))
	out = append(out, pipe{from: n.Hash, to: first, fromPos: pos, toPos: pos, kind: starts, lane: lane})

	// taken: a pipe ends there; traversed: a pipe starts, ends or passes there
	var taken, traversed, traversedByContinuing set
	for _, p := range cur {
		if p.to != n.Hash {
			traversedByContinuing.add(p.toPos)
		}
	}
	traverse := func(from, to int) {
		for i := min(from, to); i <= max(from, to); i++ {
			traversed.add(i)
		}
		taken.add(to)
	}
	nextContinuing, nextNew := 0, 0
	for _, p := range cur {
		switch {
		case p.to == n.Hash:
			out = append(out, pipe{from: p.from, to: p.to, fromPos: p.toPos, toPos: pos, kind: terminates, lane: p.lane})
			traverse(p.toPos, pos)
		case p.toPos < pos:
			for traversed.has(nextContinuing) {
				nextContinuing++
			}
			out = append(out, pipe{from: p.from, to: p.to, fromPos: p.toPos, toPos: nextContinuing, kind: continues, lane: p.lane})
			traverse(p.toPos, nextContinuing)
		}
	}
	for i := 1; i < len(n.Parents); i++ {
		// a new pipe may not end where a pipe ends or a continuing pipe passes
		for taken.has(nextNew) || traversedByContinuing.has(nextNew) {
			nextNew++
		}
		out = append(out, pipe{from: n.Hash, to: n.Parents[i], fromPos: pos, toPos: nextNew, kind: starts, lane: *next})
		*next++
		taken.add(nextNew)
	}
	for _, p := range cur {
		if p.to != n.Hash && p.toPos > pos {
			// moves left into a free spot
			last := p.toPos
			for i := p.toPos; i > pos && !taken.has(i) && !traversed.has(i); i-- {
				last = i
			}
			out = append(out, pipe{from: p.from, to: p.to, fromPos: p.toPos, toPos: last, kind: continues, lane: p.lane})
			traverse(p.toPos, last)
		}
	}
	slices.SortStableFunc(out, func(a, b pipe) int {
		if a.toPos == b.toPos {
			return cmp.Compare(a.kind, b.kind)
		}
		return cmp.Compare(a.toPos, b.toPos)
	})
	return out
}

// cell is which edges lines touch, and their lanes: lane for the glyph, rightLane for the connector after it.
type cell struct {
	up, down, left, right bool
	lane, rightLane       int
	rightSet              bool
}

func (c *cell) setUp(lane int)   { c.up, c.lane = true, lane }
func (c *cell) setDown(lane int) { c.down, c.lane = true, lane }

func (c *cell) setLeft(lane int) {
	c.left = true
	if !c.up && !c.down { // a vertical line keeps the cell's lane
		c.lane = lane
	}
}

func (c *cell) setRight(lane int, override bool) {
	c.right = true
	if !c.rightSet || override {
		c.rightLane, c.rightSet = lane, true
	}
}

// render is lazygit's renderPipeSet with box drawing symbols.
func render(pipes []pipe, maxLanes int) Row {
	maxPos, commitPos, startCount := 0, 0, 0
	for _, p := range pipes {
		switch p.kind {
		case starts:
			startCount++
			commitPos = p.fromPos
		case terminates:
			commitPos = p.toPos
		}
		maxPos = max(maxPos, p.right())
	}
	cells := make([]cell, maxPos+1)
	draw := func(p pipe, override bool) {
		if l, r := p.left(), p.right(); l != r {
			for i := l + 1; i < r; i++ {
				cells[i].setLeft(p.lane)
				cells[i].setRight(p.lane, override)
			}
			cells[l].setRight(p.lane, override)
			cells[r].setLeft(p.lane)
		}
		if p.kind == starts || p.kind == continues {
			cells[p.toPos].setDown(p.lane)
		}
		if p.kind == terminates || p.kind == continues {
			cells[p.fromPos].setUp(p.lane)
		}
	}
	for _, p := range pipes {
		if p.kind == starts {
			draw(p, true)
		}
	}
	for _, p := range pipes {
		switch {
		case p.kind == starts:
		case p.kind == terminates && p.fromPos == commitPos && p.toPos == commitPos:
			// the commit glyph keeps the commit's own lane
			cells[commitPos].up = p.from != startHash
		default:
			draw(p, false)
		}
	}
	for _, p := range pipes {
		if p.kind == starts && p.to == emptyTree {
			cells[p.toPos].down = false // nothing below a root commit
		}
	}

	merge := startCount > 1
	row := Row{Cells: make([]Cell, 0, 2*len(cells))}
	for i, c := range cells {
		if maxLanes > 0 && i == maxLanes {
			row.Cells = append(row.Cells, collapse(cells[i:], i, commitPos, merge)...)
			break
		}
		g := Cell{Glyph: box(c.up, c.down, c.left, c.right), Lane: c.lane}
		if i == commitPos {
			g = Cell{Glyph: '●', Lane: c.lane, Commit: true, Merge: merge}
			if merge {
				g.Glyph = '◉'
			}
		}
		conn := Cell{Glyph: ' '}
		if c.right {
			conn = Cell{Glyph: '─', Lane: c.lane}
			if c.rightSet {
				conn.Lane = c.rightLane
			}
		}
		row.Cells = append(row.Cells, g, conn)
	}
	return row
}

// collapse is the … cell for the lanes from pos on, or nothing when they are blank.
func collapse(rest []cell, pos, commitPos int, merge bool) []Cell {
	if commitPos >= pos {
		return []Cell{{Glyph: '…', Lane: rest[commitPos-pos].lane, Commit: true, Merge: merge}}
	}
	for _, c := range rest {
		if c.up || c.down || c.left || c.right {
			return []Cell{{Glyph: '…', Lane: c.lane}}
		}
	}
	return nil
}

// box is the glyph for the edges a cell's lines touch. Lines through a vertical line are drawn ┼ ├ ┤ (DESIGN
// glyph set), where lazygit draws │; ends that touch one edge only are drawn as full lines.
func box(up, down, left, right bool) rune {
	switch {
	case up && down && left && right:
		return '┼'
	case up && down && left:
		return '┤'
	case up && down && right:
		return '├'
	case up && down, up && !left && !right, down && !left && !right:
		return '│'
	case up && left && right:
		return '┴'
	case up && left:
		return '╯'
	case up && right:
		return '╰'
	case down && left && right:
		return '┬'
	case down && left:
		return '╮'
	case down && right:
		return '╭'
	case left || right:
		return '─'
	}
	return ' '
}
