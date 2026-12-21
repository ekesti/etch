package hit

import "math"

const (
	hitGridMinRegions   = 128
	hitGridMaxCells     = 16384
	hitGridMaxSpanCells = 64
)

type gridEntry struct {
	idx, prev uint32
}
type hitXFGrid struct {
	minX, minY, maxX, maxY, invCellW, invCellH float64
	cols, rows, count                          int
	heads                                      []uint32
	nodes                                      []gridEntry
}
type hitIndexStream struct {
	nodes   []gridEntry
	cur, xf uint32
}

// buildAllGrids populates every active transform's spatial grid in two linear O(N) passes
// over prepared regions instead of scanning all N regions per transform (O(N*K)).
func (x *Index) buildAllGrids() {
	n := int(x.maxXFIdx) + 1
	if cap(x.xfGrids) < n {
		x.xfGrids = make([]hitXFGrid, n)
	} else {
		x.xfGrids = x.xfGrids[:n]
	}
	infP, infN := math.Inf(1), math.Inf(-1)
	for _, xf := range x.activeXFs {
		g := &x.xfGrids[xf]
		g.nodes, g.cols, g.rows, g.count = g.nodes[:0], 0, 0, 0
		g.minX, g.minY, g.maxX, g.maxY = infP, infP, infN, infN
	}
	for i := range x.prepared {
		p := &x.prepared[i]
		if p.culled {
			continue
		}
		g := &x.xfGrids[p.xfIdx]
		g.minX = min(g.minX, float64(p.minX))
		g.minY = min(g.minY, float64(p.minY))
		g.maxX = max(g.maxX, float64(p.maxX))
		g.maxY = max(g.maxY, float64(p.maxY))
		g.count++
	}
	for _, xf := range x.activeXFs {
		g := &x.xfGrids[xf]
		if g.count == 0 {
			continue
		}
		spanW, spanH := max(g.maxX-g.minX, 1.0), max(g.maxY-g.minY, 1.0)
		tc := min(max(g.count, 16), hitGridMaxCells)
		g.cols = min(max(int(math.Ceil(math.Sqrt(float64(tc)*(spanW/spanH)))), 1), tc)
		g.rows = min(max(tc/g.cols, 1), tc)
		g.invCellW, g.invCellH = float64(g.cols)/spanW, float64(g.rows)/spanH
		cells := g.cols * g.rows
		if cap(g.heads) < cells+1 {
			g.heads = make([]uint32, cells+1)
		}
		g.heads = g.heads[:cells+1]
		clear(g.heads)
	}
	for i := range x.prepared {
		p := &x.prepared[i]
		if p.culled {
			continue
		}
		g := &x.xfGrids[p.xfIdx]
		if g.count == 0 {
			continue
		}
		cells := g.cols * g.rows
		cx0, cx1 := gridCell(p.minX, g.minX, g.invCellW, g.cols), gridCell(p.maxX, g.minX, g.invCellW, g.cols)
		cy0, cy1 := gridCell(p.minY, g.minY, g.invCellH, g.rows), gridCell(p.maxY, g.minY, g.invCellH, g.rows)
		if (cx1-cx0+1)*(cy1-cy0+1) > hitGridMaxSpanCells {
			cx0, cx1, cy0, cy1 = cells, cells, 0, 0
		}
		for cy := cy0; cy <= cy1; cy++ {
			for cx := cx0; cx <= cx1; cx++ {
				cell := cy*g.cols + cx
				g.nodes = append(g.nodes, gridEntry{uint32(i), g.heads[cell]})
				g.heads[cell] = uint32(len(g.nodes))
			}
		}
	}
	x.gridsBuilt = true
}
func gridCell(v float32, minV, inv float64, n int) int {
	return min(max(int(math.Floor((float64(v)-minV)*inv)), 0), n-1)
}
func (x *Index) gatherQueryStreams() ([]hitIndexStream, bool) {
	if len(x.prepared) < hitGridMinRegions {
		return nil, false
	}
	if !x.gridsBuilt {
		x.buildAllGrids()
	}
	streams := x.mergeStreams[:0]
	for _, xf := range x.activeXFs {
		xi := int(xf)
		if xi >= len(x.xfPts) || !x.xfPts[xi].ok {
			continue
		}
		g := &x.xfGrids[xi]
		if g.count == 0 {
			continue
		}
		if lx, ly := x.xfPts[xi].lx, x.xfPts[xi].ly; float64(lx) >= g.minX && float64(lx) < g.maxX && float64(ly) >= g.minY && float64(ly) < g.maxY {
			c := gridCell(ly, g.minY, g.invCellH, g.rows)*g.cols + gridCell(lx, g.minX, g.invCellW, g.cols)
			for _, h := range [2]uint32{g.heads[c], g.heads[g.cols*g.rows]} {
				if h != 0 {
					streams = append(streams, hitIndexStream{g.nodes, h, uint32(xi)})
				}
			}
		}
	}
	return streams, true
}
