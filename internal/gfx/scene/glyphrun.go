package scene

import "math"

const maxGlyphRunDeltaDIP = float32(2000.0)

// GlyphPosInput describes one shaped glyph in block-local DIPs prior to chunking.
type GlyphPosInput struct {
	X, Y             float32
	MetricIdx, Flags uint16
	LineIdx          uint32
}

// EmitGlyphRunChunks packs glyphs into chunked KindGlyphRun Items, CullBounds, and 8B GlyphInsts.
// Item.Geom stores {anchorX, anchorY, float32(glyphStart), float32(chunkLen)}; Item.Param stores
// {bitcast(glyphStart), float32(chunkLen), 1.0, 0}. Splits at MaxGlyphsPerRun (16), on LineIdx
// change, or before |dx|/|dy| from the chunk anchor exceeds 2000 DIPs (int16 12.4 safety).
func EmitGlyphRunChunks(sc *GPUScene, glyphs []GlyphPosInput, originX, originY float32, color [4]float32,
	paramID ParamID, xfIdx uint16, clipIdx int32, spanID, psoBucket uint32) (itemCount uint32) {
	if sc == nil {
		return 0
	}
	return AppendGlyphRunChunks(&sc.Items, &sc.Bounds, &sc.Glyphs, sc.GlyphMetrics, glyphs, originX, originY, color, paramID, xfIdx, clipIdx, spanID, psoBucket)
}

// AppendGlyphRunChunks packs glyphs into caller-owned Items, CullBounds, and GlyphInst slices.
func AppendGlyphRunChunks(items *[]Item, bounds *[]CullBounds, dstGlyphs *[]GlyphInst, metrics []GlyphMetric,
	glyphs []GlyphPosInput, originX, originY float32, color [4]float32,
	paramID ParamID, xfIdx uint16, clipIdx int32, spanID, psoBucket uint32) (itemCount uint32) {
	if items == nil || bounds == nil || dstGlyphs == nil || len(glyphs) == 0 {
		return 0
	}
	for i := 0; i < len(glyphs); {
		ax, ay, line := originX+glyphs[i].X, originY+glyphs[i].Y, glyphs[i].LineIdx
		glyphStart := uint32(len(*dstGlyphs))
		var chunkFlags ItemFlags
		minX, minY := float32(math.Inf(1)), float32(math.Inf(1))
		maxX, maxY := float32(math.Inf(-1)), float32(math.Inf(-1))
		chunkLen := 0
		for i < len(glyphs) && chunkLen < MaxGlyphsPerRun {
			g := glyphs[i]
			gx, gy := originX+g.X, originY+g.Y
			dx, dy := gx-ax, gy-ay
			if chunkLen > 0 && (g.LineIdx != line || dx > maxGlyphRunDeltaDIP || dx < -maxGlyphRunDeltaDIP || dy > maxGlyphRunDeltaDIP || dy < -maxGlyphRunDeltaDIP) {
				break
			}
			*dstGlyphs = append(*dstGlyphs, GlyphInst{
				DXQ4: int16(math.Round(float64(dx) * 16.0)), DYQ4: int16(math.Round(float64(dy) * 16.0)),
				MetricIdx: g.MetricIdx, Flags: g.Flags,
			})
			chunkFlags |= ItemFlags(g.Flags) &^ (FlagOpaqueRect | FlagColorEmoji | FlagSubpixel)
			var gw, gh float32
			if int(g.MetricIdx) < len(metrics) {
				gw, gh = max(metrics[g.MetricIdx].W, 0), max(metrics[g.MetricIdx].H, 0)
			}
			minX, minY, maxX, maxY = min(minX, gx), min(minY, gy), max(maxX, gx+gw), max(maxY, gy+gh)
			chunkLen++
			i++
		}
		*items = append(*items, Item{
			Geom: [4]float32{ax, ay, float32(glyphStart), float32(chunkLen)}, Color0: color,
			Param: [4]float32{math.Float32frombits(glyphStart), float32(chunkLen), 1.0, 0},
			Kind:  PackItemKind(KindGlyphRun, paramID, 0), ClipIdx: clipIdx, XFFlags: PackXFFlags(xfIdx, chunkFlags),
		})
		*bounds = append(*bounds, CullBounds{
			LX0: minX - SlugEarlyBreakPad, LY0: minY - SlugEarlyBreakPad,
			LX1: maxX + SlugEarlyBreakPad, LY1: maxY + SlugEarlyBreakPad,
			XFFlags: PackXFFlags(xfIdx, chunkFlags), GlyphCount: uint32(chunkLen), SpanID: spanID, PSOBucket: psoBucket,
		})
		itemCount++
	}
	return itemCount
}
