package excel

import (
	"slices"

	"github.com/IEP/workbench/internal/apperr"
)

// mergeFiller gives every cell of a merged range the value of its top-left cell while rows stream top
// to bottom. Only merges overlapping the current row are kept active, so large sheets with many merges
// stay cheap.
type mergeFiller struct {
	pending        []Merge
	active         []Merge
	values         map[Merge]Cell
	next           int
	minCol, maxCol int
}

// newMergeFiller only fills columns minCol..maxCol, so work per row is bounded by the region being read.
func newMergeFiller(merges []Merge, minCol, maxCol int) *mergeFiller {
	p := slices.Clone(merges)
	slices.SortStableFunc(p, func(a, b Merge) int { return a.FirstRow - b.FirstRow })
	return &mergeFiller{pending: p, values: map[Merge]Cell{}, minCol: minCol, maxCol: min(maxCol, MaxColumns-1)}
}

// apply fills one row (0-based sheet row index). It never changes cells; it returns cells itself or a
// filled copy.
func (f *mergeFiller) apply(row0 int, cells []Cell) ([]Cell, error) {
	f.active = slices.DeleteFunc(f.active, func(m Merge) bool { return m.LastRow < row0 })
	for f.next < len(f.pending) && f.pending[f.next].FirstRow <= row0 {
		m := f.pending[f.next]
		f.next++
		if m.LastRow < row0 {
			continue
		}
		// Excel never writes overlapping merges. Refusing them keeps the active merges on any row
		// disjoint, so filling a row costs at most one pass over its columns.
		for _, a := range f.active {
			if m.FirstCol <= a.LastCol && a.FirstCol <= m.LastCol {
				return nil, apperr.Invalid("The sheet has overlapping merged cells.")
			}
		}
		f.active = append(f.active, m)
	}
	if len(f.active) == 0 {
		return cells, nil
	}
	out := cells
	copied := false
	for _, m := range f.active {
		if m.FirstRow == row0 {
			v := emptyCell
			if m.FirstCol < len(cells) {
				v = cells[m.FirstCol]
			}
			f.values[m] = v
		}
		v := f.values[m]
		if v.IsEmpty() {
			continue
		}
		from, to := max(m.FirstCol, f.minCol), min(m.LastCol, f.maxCol)
		if from > to {
			continue
		}
		if !copied {
			out = slices.Clone(out)
			copied = true
		}
		if len(out) <= to {
			out = append(out, make([]Cell, to+1-len(out))...)
		}
		for c := from; c <= to; c++ {
			if out[c].IsEmpty() {
				out[c] = v
			}
		}
	}
	return out, nil
}
