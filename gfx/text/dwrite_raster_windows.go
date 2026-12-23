//go:build windows && (amd64 || arm64)

package text

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"runtime"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/text/width"
)

// dwScratchPool provides per-call byte buffers for DirectWrite 3x1 alpha
// textures so concurrent e.glyph calls never race on a shared engine slice.
var dwScratchPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 1024)
		return &b
	},
}

func acquireDWScratch(n int) (*[]byte, []byte) {
	bp := dwScratchPool.Get().(*[]byte)
	if cap(*bp) < n {
		*bp = make([]byte, n)
	}
	return bp, (*bp)[:n]
}

func releaseDWScratch(bp *[]byte) {
	if cap(*bp) <= 256<<10 {
		dwScratchPool.Put(bp)
	}
}

// settings reads the system's settings for text once: the rendering
// parameters DirectWrite makes of them (gamma, contrast, ClearType level,
// pixel geometry) and how the system smooths fonts.
func (e *dwrite) settings() {
	e.settingsOnce.Do(func() {
		e.clearLevel = 1
		e.gamma = 1.8
		if failed(call(e.factory, factoryCreateRenderingParams, uintptr(unsafe.Pointer(&e.params)))) {
			e.params = 0
			e.buildGrayLUTs()
			return
		}
		gamma := dwParamsGetGamma(e.params)
		if gamma <= 0 {
			gamma = 1.8
		}
		e.gamma = min(max(gamma, 1.0), 2.2)
		contrast := dwParamsGetEnhancedContrast(e.params)
		gray := contrast
		if p1 := queryInterface(e.params, &iidIDWriteRendParams1); p1 != 0 {
			gray = dwParams1GetGrayscaleEnhancedContrast(p1)
			release(p1)
		}
		e.clearLevel = dwParamsGetClearTypeLevel(e.params)
		geometry := call(e.params, paramsGetPixelGeometry)
		e.text = textParams{GammaRatios: gammaRatios(e.gamma), Contrast: gray, SubpixelContrast: contrast}
		e.bgr = geometry == pixelGeometryBGR
		var smooth int32
		var kind uint32
		procSystemParams.Call(spiGetFontSmoothing, 0, uintptr(unsafe.Pointer(&smooth)), 0)
		procSystemParams.Call(spiGetFontSmoothingType, 0, uintptr(unsafe.Pointer(&kind)), 0)
		e.aliased = smooth == 0 || call(e.params, paramsGetRenderingMode) == renderingModeAliased
		e.clearType = !e.aliased && kind == feFontSmoothingClearType && geometry != pixelGeometryFlat
		e.buildGrayLUTs()
	})
}

// buildGrayLUTs precomputes DirectWrite grayscale contrast/gamma enhancement
// tables (DWrite_EnhanceContrast: a*(k+1)/(a*k+1)) driven by the system's
// IDWriteRenderingParams1 grayscale enhanced contrast and display gamma.
// Lighter shades receive stronger stem compensation for sRGB blending on dark
// surfaces, matching DirectWrite/Direct2D perceptual weight while staying
// crisp alongside GPU alpha blending on 100%/125% DPI displays.
func (e *dwrite) buildGrayLUTs() {
	c := max(e.text.Contrast, 0)
	gammaBoost := min(max((e.gamma-1.0)/1.2, 0), 1)
	fill := func(dst *[256]byte, k float32) {
		for i := range 256 {
			if i == 0 || i == 255 || k <= 0 {
				dst[i] = byte(i)
				continue
			}
			a := float32(i) / 255
			v := a * (k + 1) / (a*k + 1)
			dst[i] = uint8(min(max(v*255+0.5, 0), 255))
		}
	}
	baseFactors := [shadesCount + 1][2]float32{
		{0.28, 0.12}, // shade 0 (dark text on light bg)
		{0.45, 0.18}, // shade 1
		{0.62, 0.24}, // shade 2
		{0.80, 0.30}, // shade 3 (light text on dark bg)
		{1.05, 0.35}, // shadeThick
	}
	for s := range shadesCount + 1 {
		scale := c
		if glyphShade(s) == shadeThick {
			scale = max(c, 0.5)
		}
		k := scale * (baseFactors[s][0] + baseFactors[s][1]*gammaBoost)
		fill(&e.grayLUT[s], k)
		fill(&e.thinLUT[s], k+0.45*max(scale, 0.5))
	}
}

func (e *dwrite) grayLUTFor(shade glyphShade, thin bool) *[256]byte {
	idx := min(int(shade), shadesCount)
	if thin {
		return &e.thinLUT[idx]
	}
	return &e.grayLUT[idx]
}

func applyGrayLUT(pix []byte, lut *[256]byte) {
	for i, v := range pix {
		pix[i] = lut[v]
	}
}

func (e *dwrite) textParams() (textParams, bool) {
	e.settings()
	if e.aliased {
		return textParams{}, false
	}
	return e.text, e.clearType
}

// mode returns the rendering mode and grid fitting DirectWrite recommends
// for a font at scale pixels per DIP, as Direct2D draws it with: from
// Windows 10, with natural symmetric rendering downsampled at high
// resolutions (IDWriteFontFace3).
func (e *dwrite) mode(f *Font, scale float32) (mode, gridFit uintptr) {
	if e.aliased {
		return renderingModeAliased, gridFitModeDefault
	}
	if f == nil || f.native == 0 || !validRasterScale(scale) {
		return renderingModeNaturalSymmetric, gridFitModeDefault
	}
	defer runtime.KeepAlive(f)
	mode, gridFit = renderingModeNaturalSymmetric, gridFitModeDefault
	face := uintptr(0)
	isFace3 := false
	if e.factory3 != 0 {
		face = queryInterface(f.native, &iidIDWriteFontFace3)
		isFace3 = face != 0
	}
	if face == 0 {
		face = queryInterface(f.native, &iidIDWriteFontFace2)
	}
	if face == 0 {
		return mode, gridFit
	}
	defer release(face)
	var m, g uint32
	var hr uintptr
	if isFace3 {
		hr = dwFace3GetRecMode(face, f.Size, 96*scale, 96*scale, 0, 0, outlineThresholdAntialiased, measuringModeNatural, e.params, &m, &g)
	} else {
		hr = dwFace2GetRecMode(face, f.Size, 96*scale, 96*scale, 0, 0, outlineThresholdAntialiased, measuringModeNatural, e.params, &m, &g)
	}
	if failed(hr) || m == 0 {
		return mode, gridFit
	}
	// Glyph run analyses draw no outlines, which large text recommends.
	if m == renderingModeOutline {
		m = renderingModeNaturalSymmetric
	}
	return uintptr(m), uintptr(g)
}

// positions are those DirectWrite rasterizes glyphs at in their rendering
// mode, the nearest to the pen: six a pixel for ClearType, eight in
// natural, four in natural symmetric and two in downsampled rendering, and
// whole pixels in aliased and GDI rendering.
func (e *dwrite) positions(f *Font, scale float32, subpixel bool) (int, bool) {
	if f == nil || f.native == 0 || !validRasterScale(scale) {
		return 1, true
	}
	defer runtime.KeepAlive(f)
	e.settings()
	mode, _ := e.mode(f, scale)
	switch {
	case mode == renderingModeAliased || mode == renderingModeGDIClassic || mode == renderingModeGDINatural:
		return 1, true
	case subpixel && e.clearType:
		return 6, true
	case mode == renderingModeNatural:
		return 8, true
	case mode == renderingModeDownsampled:
		return 2, true
	}
	return 4, true
}

// decorate places underlines and strikethroughs as Direct2D draws a text
// layout's, run by run along their advances: an underline at its font's
// offset, rounded to whole pixels, from the baseline DirectWrite snaps, a
// strikethrough at its offset from the baseline as laid out, both as thick
// as the font says, with their edges where Direct2D's eight samples across
// and down a pixel put them.
func (e *dwrite) decorate(r decoRange) []Stroke {
	s := r.scale
	base := r.baseline() * s
	var out []Stroke
	r.runs(func(f *Font, i, j int) {
		x0, x1 := r.span(i, j)
		var top, thick float32
		if r.d == Underline {
			top = float32(math.Round(float64(base))) + float32(math.Round(float64(-f.underlineTop*s)))
			thick = f.underlineThick * s
		} else {
			top = base - f.strikeTop*s
			thick = f.strikeThick * s
		}
		out = append(out, Stroke{X0: eighths((r.x + x0) * s), X1: eighths((r.x + x1) * s), Top: eighths(top), Bottom: eighths(top + thick)})
	})
	return out
}

// eighths moves an edge to where Direct2D's coverage puts it: rasterizing
// with eight samples across and down each pixel, at (k+0.5)/8.
func eighths(v float32) float32 { return float32(math.Ceil(float64(v)*8-0.5)) / 8 }

// baseline is the nearest whole pixel, where DirectWrite snaps baselines.
func (e *dwrite) baseline(y float32) float32 { return float32(math.Round(float64(y))) }

func (e *dwrite) useSubpixel(subpixel bool, mode uintptr) bool {
	return subpixel && e.clearType && mode != renderingModeAliased
}

func (e *dwrite) glyph(f *Font, id uint32, scale, dx float32, shade glyphShade, subpixel bool) bitmap {
	if f == nil || f.native == 0 || !validRasterScale(scale) || math.IsNaN(float64(dx)) || math.IsInf(float64(dx), 0) {
		return bitmap{}
	}
	defer runtime.KeepAlive(f)
	e.settings()
	missing := id == dwGlyphMissing
	index := uint16(id)
	if missing {
		index = 0
	}
	var advance float32
	run := dwGlyphRun{fontFace: f.native, fontEmSize: f.Size * scale, glyphCount: 1, glyphIndices: &index, glyphAdvances: &advance}
	if shifts, ok := f.data.(*cellShifts); ok {
		shifts.mu.RLock()
		shift := shifts.m[id]
		shifts.mu.RUnlock()
		dx += shift * scale
	}
	if f.isColor() && !missing {
		if b, ok := e.colorGlyph(&run, dx); ok {
			return b
		}
	}
	mode, gridFit := e.mode(f, scale)
	subpixel = e.useSubpixel(subpixel, mode)
	a, r, ok := e.analyzeAs(&run, dx, 0, mode, gridFit, subpixel)
	if !ok {
		if missing {
			return dwMissingGlyphTofu(f, scale)
		}
		return bitmap{}
	}
	defer release(a)
	w, h := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || h <= 0 || w > 2048 || h > 2048 {
		return bitmap{}
	}
	if subpixel {
		pix := e.subpixels(a, r)
		if pix == nil {
			if missing {
				return dwMissingGlyphTofu(f, scale)
			}
			return bitmap{}
		}
		return bitmap{left: int(r.left), top: int(r.top), w: w, h: h, pix: pix, subpixel: true}
	}
	alpha := e.alpha(a, r, mode)
	if alpha == nil {
		if missing {
			return dwMissingGlyphTofu(f, scale)
		}
		return bitmap{}
	}
	if missing && isBlankMask(alpha) {
		return dwMissingGlyphTofu(f, scale)
	}
	if !e.aliased && mode != renderingModeAliased && (f.shaded && shade != shadeFlat || shade == shadeThick) {
		applyGrayLUT(alpha, e.grayLUTFor(shade, f.thin))
	}
	return bitmap{left: int(r.left), top: int(r.top), w: w, h: h, pix: alpha}
}

func isBlankMask(pix []byte) bool {
	for _, v := range pix {
		if v != 0 {
			return false
		}
	}
	return true
}

// dwMissingGlyphTofu draws a 1px rectangular tofu outline when a custom font's
// .notdef glyph has no visible contours, matching pango_raster_linux.go.
func dwMissingGlyphTofu(f *Font, scale float32) bitmap {
	if !validRasterScale(scale) {
		return bitmap{}
	}
	em := float32(12)
	capH := float32(9)
	if f != nil && f.Size > 0 {
		em = f.Size
		if f.CapHeight > 0 {
			capH = f.CapHeight
		} else if f.Ascent > 0 {
			capH = f.Ascent * 0.72
		} else {
			capH = em * 0.72
		}
	}
	wf := math.Round(float64(em) * 0.56 * float64(scale))
	hf := math.Round(float64(capH) * float64(scale))
	if math.IsNaN(wf) || math.IsInf(wf, 0) || math.IsNaN(hf) || math.IsInf(hf, 0) || wf > 2048 || hf > 2048 {
		return bitmap{}
	}
	w := max(int(wf), 4)
	h := max(int(hf), 6)
	pix := make([]byte, w*h)
	for x := range w {
		pix[x] = 220
		pix[(h-1)*w+x] = 220
	}
	for y := range h {
		pix[y*w] = 220
		pix[y*w+w-1] = 220
	}
	leftF := math.Round(0.06 * float64(em) * float64(scale))
	left := 1
	if !math.IsNaN(leftF) && !math.IsInf(leftF, 0) && leftF > 1 && leftF < 1<<30 {
		left = int(leftF)
	}
	return bitmap{left: left, top: -h, w: w, h: h, pix: pix}
}

func (e *dwrite) concurrentRaster() bool { return true }

// join: Direct2D draws the glyphs of a run from its glyph cache, each in
// turn.
func (e *dwrite) join() bool { return false }

// subpixels returns the ClearType coverage of an analyzed run's pixels in
// r, red, green, blue and their mean for each, at the system's ClearType
// level: none (0) is the mean of the three.
func (e *dwrite) subpixels(a uintptr, r dwRect) []byte {
	w, h := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || h <= 0 || w > 2048 || h > 2048 {
		return nil
	}
	n := 3 * w * h
	bp, buf := acquireDWScratch(n)
	defer releaseDWScratch(bp)
	if failed(call(a, glyphsCreateAlphaTexture, textureClearType3x1, uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Pointer(&buf[0])), uintptr(n))) {
		return nil
	}
	out := make([]byte, 4*w*h)
	level := min(max(e.clearLevel, 0), 1)
	for i := range w * h {
		c0, c1, c2 := buf[3*i], buf[3*i+1], buf[3*i+2]
		if e.bgr {
			c0, c2 = c2, c0
		}
		mean := (float32(c0) + float32(c1) + float32(c2)) / 3
		out[4*i+0] = uint8(mean + (float32(c0)-mean)*level + 0.5)
		out[4*i+1] = uint8(mean + (float32(c1)-mean)*level + 0.5)
		out[4*i+2] = uint8(mean + (float32(c2)-mean)*level + 0.5)
		out[4*i+3] = uint8(mean + 0.5)
	}
	return out
}

// isThin reports whether a face is of a family whose strokes are too thin
// for antialiasing, which Direct2D gives more contrast: those Windows
// Terminal lists, digitized from typewriters' typeballs.
func (e *dwrite) isThin(face uintptr) bool {
	t, ok := e.thin[face]
	if ok {
		return t
	}
	var font, fam, strs uintptr
	if !failed(call(e.system, collectionGetFontFromFace, face, uintptr(unsafe.Pointer(&font)))) {
		if !failed(call(font, fontGetFontFamily, uintptr(unsafe.Pointer(&fam)))) {
			if !failed(call(fam, familyGetFamilyNames, uintptr(unsafe.Pointer(&strs)))) {
				switch englishName(strs) {
				case "Courier New", "Fixed Miriam Transparent", "Miriam Fixed", "Rod", "Rod Transparent", "Simplified Arabic Fixed":
					t = true
				}
				release(strs)
			}
			release(fam)
		}
		release(font)
	}
	if len(e.thin) >= 1024 {
		clear(e.thin)
	}
	e.thin[face] = t
	return t
}

// emojiCluster reports whether a cluster of code units drawn with a color
// font is an emoji, drawn in color, or text, drawn in the text's color, as
// UTS #51 presents it and Core Text and Ghostty draw it: a variation
// selector says which, else the default presentation of its first
// character. Characters with emoji presentation are the regional
// indicators, flags in pairs, and some East Asian Wide ones: UAX #11 gives
// them all W, and a symbol presented as text, such as ⏺, is narrow.
// DirectWrite's fallback picks Segoe UI Emoji for either.
func emojiCluster(u16 []uint16) bool {
	for _, c := range u16 {
		switch c {
		case 0xFE0E:
			return false
		case 0xFE0F:
			return true
		}
	}
	r := rune(u16[0])
	if utf16.IsSurrogate(r) && len(u16) > 1 {
		r = utf16.DecodeRune(r, rune(u16[1]))
	}
	return r >= 0x1F1E6 && r <= 0x1F1FF || width.LookupRune(r).Kind() == width.EastAsianWide
}

// wantsEmojiPresentation reports whether a cluster drawn by a monochrome
// fallback font (such as Segoe UI Symbol or a CJK font on zh-CN Windows)
// should be promoted to Segoe UI Emoji per UTS #51 Emoji_Presentation=Yes
// or an explicit U+FE0F variation selector, while never promoting CJK
// ideographs/kana/hangul or text-presentation symbols.
func wantsEmojiPresentation(u16 []uint16) bool {
	if len(u16) == 0 {
		return false
	}
	hasVS16 := false
	hasKeycap := false
	hasZWJ := false
	for _, c := range u16 {
		switch c {
		case 0xFE0E:
			return false
		case 0xFE0F:
			hasVS16 = true
		case 0x20E3:
			hasKeycap = true
		case 0x200D:
			hasZWJ = true
		}
	}
	r := rune(u16[0])
	if utf16.IsSurrogate(r) && len(u16) > 1 {
		r = utf16.DecodeRune(r, rune(u16[1]))
	}
	if hasKeycap {
		return r == '#' || r == '*' || (r >= '0' && r <= '9')
	}
	if hasVS16 {
		// Never promote ASCII letters/digits without U+20E3; allow ©, ®, and emoji symbols.
		return r == 0x00A9 || r == 0x00AE || r >= 0x203C
	}
	if r < 0x231A {
		return false
	}
	if hasZWJ {
		return true
	}
	if r >= 0x1F000 && r <= 0x1FAFF {
		return r >= 0x1F1E6 && r <= 0x1F1FF || width.LookupRune(r).Kind() == width.EastAsianWide
	}
	// UTS #51 BMP Emoji_Presentation=Yes codepoints (never matches CJK U+3000..U+FFFF).
	switch {
	case r == 0x231A || r == 0x231B || (r >= 0x23E9 && r <= 0x23EC) || r == 0x23F0 || r == 0x23F3:
		return true
	case r == 0x25FD || r == 0x25FE:
		return true
	case r == 0x2614 || r == 0x2615 || (r >= 0x2648 && r <= 0x2653) || r == 0x267F || r == 0x2693 ||
		r == 0x26A1 || r == 0x26AA || r == 0x26AB || r == 0x26BD || r == 0x26BE || r == 0x26C4 || r == 0x26C5 ||
		r == 0x26CE || r == 0x26D4 || r == 0x26EA || r == 0x26F2 || r == 0x26F3 || r == 0x26F5 || r == 0x26FA || r == 0x26FD:
		return true
	case r == 0x2705 || r == 0x270A || r == 0x270B || r == 0x2728 || r == 0x274C || r == 0x274E ||
		(r >= 0x2753 && r <= 0x2755) || r == 0x2757 || (r >= 0x2795 && r <= 0x2797) || r == 0x27B0 || r == 0x27BF:
		return true
	case r == 0x2B1B || r == 0x2B1C || r == 0x2B50 || r == 0x2B55:
		return true
	}
	return false
}

// emojiGlyph promotes a monochrome fallback glyph of an Emoji_Presentation=Yes
// cluster (for example U+2B50 or keycap 1️⃣ when DirectWrite falls back to
// Segoe UI Symbol or a CJK font) to Segoe UI Emoji's color glyph(s).
// Multi-codepoint clusters (keycaps with U+20E3, ZWJ sequences, skin-tone
// modifiers) are shaped in full via IDWriteTextLayout so trailing codepoints
// are never truncated.
func (e *dwrite) emojiGlyph(r dwRun, c []uint16, adv float32) ([]Glyph, bool) {
	if len(c) == 0 || !e.hasSystem("Segoe UI Emoji") {
		return nil, false
	}
	firstLen := 1
	ch := uint32(c[0])
	if utf16.IsSurrogate(rune(ch)) && len(c) > 1 {
		ch = uint32(utf16.DecodeRune(rune(ch), rune(c[1])))
		firstLen = 2
	}
	simple := len(c) == firstLen || (len(c) == firstLen+1 && c[firstLen] == 0xFE0F)
	if simple {
		ef := e.font(Style{Family: "Segoe UI Emoji", Size: r.size})
		if ef == nil || !ef.isColor() {
			return nil, false
		}
		var eid uint16
		call(ef.native, faceGetGlyphIndices, uintptr(unsafe.Pointer(&ch)), 1, uintptr(unsafe.Pointer(&eid)))
		if eid == 0 {
			return nil, false
		}
		var gm dwGlyphMetrics
		var fm dwFontMetrics
		call(ef.native, faceGetMetrics, uintptr(unsafe.Pointer(&fm)))
		if !failed(call(ef.native, faceGetDesignGlyphMetrics, uintptr(unsafe.Pointer(&eid)), 1, uintptr(unsafe.Pointer(&gm)), 0)) {
			if w := float32(gm.advanceWidth) * r.size / float32(max(fm.designUnitsPerEm, 1)); w > adv {
				adv = w
			}
		}
		return []Glyph{{Font: ef, ID: uint32(eid), Advance: adv}}, true
	}
	return e.shapeEmojiCluster(r.size, c, adv)
}

// shapeEmojiCluster shapes a multi-codepoint emoji cluster (keycaps, ZWJ
// sequences, modifiers) with Segoe UI Emoji via IDWriteTextLayout.
func (e *dwrite) shapeEmojiCluster(size float32, c []uint16, minAdv float32) ([]Glyph, bool) {
	format := e.format(Style{Family: "Segoe UI Emoji", Size: size})
	if format == 0 || len(c) == 0 {
		return nil, false
	}
	var layout uintptr
	if failed(dwCreateTextLayout(e.factory, &c[0], uint32(len(c)), format, 0, maxLayoutHeight, &layout)) || layout == 0 {
		return nil, false
	}
	defer release(layout)
	call(layout, formatSetWordWrapping, wordWrappingNoWrap)
	var runs []dwRun
	var pinner runtime.Pinner
	pinner.Pin(&runs)
	dwLayoutDraw(layout, uintptr(unsafe.Pointer(&runs)), textRenderer(), 0, 0)
	pinner.Unpin()
	if len(runs) == 0 {
		return nil, false
	}
	var out []Glyph
	for _, run := range runs {
		if len(run.glyphs) == 0 {
			continue
		}
		ef := e.fontOf(run.face, size, false, false)
		if ef == nil || !ef.isColor() {
			return nil, false
		}
		for i, gid := range run.glyphs {
			if gid == 0 {
				return nil, false
			}
			var off dwGlyphOffset
			if run.offsets != nil && i < len(run.offsets) {
				off = run.offsets[i]
			}
			var a float32
			if i < len(run.advances) {
				a = run.advances[i]
			}
			out = append(out, Glyph{Font: ef, ID: uint32(gid), Advance: a, X: off.advanceOffset, Y: -off.ascenderOffset})
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	if len(out) == 1 && out[0].Advance < minAdv {
		out[0].Advance = minAdv
	}
	return out, true
}

// textGlyph returns the font and glyph that draw glyph id of a run of a
// color font, of a cluster c presented as text (emojiCluster), alone when
// it is the cluster's only glyph: Segoe UI Symbol's glyph of the cluster's
// character, as Windows has that monochrome font for most symbols Segoe UI
// Emoji draws in color, else id's outline in monochrome. The glyph keeps
// the advance the run laid it out with, cell, and Segoe UI Symbol's,
// narrower, draws in the middle of it (cellShifts).
func (e *dwrite) textGlyph(r dwRun, c []uint16, id uint32, cell float32, alone bool) (*Font, uint32) {
	if alone && e.hasSystem("Segoe UI Symbol") {
		ch := uint32(c[0])
		if utf16.IsSurrogate(rune(ch)) && len(c) > 1 {
			ch = uint32(utf16.DecodeRune(rune(ch), rune(c[1])))
		}
		var sid uint16
		if sf := e.font(Style{Family: "Segoe UI Symbol", Size: r.size}); sf != nil {
			call(sf.native, faceGetGlyphIndices, uintptr(unsafe.Pointer(&ch)), 1, uintptr(unsafe.Pointer(&sid)))
			if sid != 0 {
				f := e.fontOf(sf.native, r.size, false, true)
				shifts := f.data.(*cellShifts)
				shifts.mu.RLock()
				_, ok := shifts.m[uint32(sid)]
				shifts.mu.RUnlock()
				if !ok {
					var gm dwGlyphMetrics
					var fm dwFontMetrics
					call(f.native, faceGetMetrics, uintptr(unsafe.Pointer(&fm)))
					shift := float32(0)
					if !failed(call(f.native, faceGetDesignGlyphMetrics, uintptr(unsafe.Pointer(&sid)), 1, uintptr(unsafe.Pointer(&gm)), 0)) {
						w := float32(gm.advanceWidth) * r.size / float32(max(fm.designUnitsPerEm, 1))
						shift = max(cell-w, 0) / 2
					}
					shifts.mu.Lock()
					if _, exists := shifts.m[uint32(sid)]; !exists {
						shifts.m[uint32(sid)] = shift
					}
					shifts.mu.Unlock()
				}
				return f, uint32(sid)
			}
		}
	}
	return e.fontOf(r.face, r.size, true, false), id
}

// isColor reports whether a font face has color glyphs.
func isColor(face uintptr) bool {
	f2 := queryInterface(face, &iidIDWriteFontFace2)
	if f2 == 0 {
		return false
	}
	defer release(f2)
	return call(f2, face2IsColorFont) != 0
}

// analyze returns the grayscale glyph run analysis of a run drawn at
// (x, y), in natural symmetric rendering, and the bounds of its pixels.
func (e *dwrite) analyze(run *dwGlyphRun, x, y float32) (uintptr, dwRect, bool) {
	mode := uintptr(renderingModeNaturalSymmetric)
	if e.aliased {
		mode = renderingModeAliased
	}
	return e.analyzeAs(run, x, y, mode, gridFitModeDefault, false)
}

// analyzeAs returns the glyph run analysis of a run drawn at (x, y) in a
// rendering mode and grid fitting, with ClearType if clearType, and the
// bounds of its pixels.
func (e *dwrite) analyzeAs(run *dwGlyphRun, x, y float32, mode, gridFit uintptr, clearType bool) (uintptr, dwRect, bool) {
	var a uintptr
	var hr uintptr
	if e.factory2 != 0 {
		antialias := uintptr(antialiasModeGrayscale)
		if clearType {
			antialias = antialiasModeClearType
		}
		// IDWriteFactory3 takes the rendering modes of Windows 10 too.
		if e.factory3 != 0 {
			hr = dwFactory3CreateGlyphRunAnalysis(e.factory3, run, 0, mode, measuringModeNatural, gridFit, antialias, x, y, &a)
		} else {
			hr = dwFactory2CreateGlyphRunAnalysis(e.factory2, run, 0, mode, measuringModeNatural, gridFit, antialias, x, y, &a)
		}
	} else {
		hr = dwCreateGlyphRunAnalysis(e.factory, run, 1, 0, mode, measuringModeNatural, x, y, &a)
	}
	if failed(hr) || a == 0 {
		return 0, dwRect{}, false
	}
	var r dwRect
	if failed(call(a, glyphsGetAlphaTextureBound, e.texture(mode, clearType), uintptr(unsafe.Pointer(&r)))) || r.right <= r.left || r.bottom <= r.top {
		release(a)
		return 0, dwRect{}, false
	}
	return a, r, true
}

// texture returns the kind of texture a glyph run analysis gives: aliased
// in aliased rendering, ClearType's three values a pixel for ClearType,
// and otherwise, with IDWriteFactory2, grayscale coverage. Without it
// analyses give ClearType only, which alpha averages.
func (e *dwrite) texture(mode uintptr, clearType bool) uintptr {
	if mode == renderingModeAliased || e.factory2 != 0 && !clearType {
		return textureAliased1x1
	}
	return textureClearType3x1
}

// alpha returns the coverage of an analyzed run's pixels in r.
func (e *dwrite) alpha(a uintptr, r dwRect, mode uintptr) []byte {
	w, h := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || h <= 0 || w > 2048 || h > 2048 {
		return nil
	}
	out := make([]byte, w*h)
	if e.factory2 != 0 || e.aliased || mode == renderingModeAliased {
		if failed(call(a, glyphsCreateAlphaTexture, textureAliased1x1, uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)))) {
			return nil
		}
		return out
	}
	n := 3 * w * h
	bp, buf := acquireDWScratch(n)
	defer releaseDWScratch(bp)
	if failed(call(a, glyphsCreateAlphaTexture, textureClearType3x1, uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Pointer(&buf[0])), uintptr(n))) {
		return nil
	}
	for i := range out {
		out[i] = uint8((uint16(buf[3*i]) + uint16(buf[3*i+1]) + uint16(buf[3*i+2]) + 1) / 3)
	}
	return out
}

// colorGlyph draws a glyph of a color font layer by layer using
// IDWriteFactory4::TranslateColorGlyphRun (supporting COLR, CBDT/SBIX PNG,
// and premultiplied BGRA color bitmaps) with fallback to IDWriteFactory2,
// or reports that it has no color (including pure foreground-palette glyphs,
// which fall through to the monochrome mask path so renderers tint them in
// the exact text foreground color).
func (e *dwrite) colorGlyph(run *dwGlyphRun, dx float32) (bitmap, bool) {
	type colorLayer struct {
		r     dwRect
		alpha []byte     // coverage mask for vector layers
		rgba  []byte     // premultiplied RGBA for bitmap color layers (CBDT/SBIX)
		color [4]float32 // RGBA for vector layers
	}
	var ls []colorLayer
	var box dwRect
	hasPaletteColor := false
	addBox := func(r dwRect) {
		if len(ls) == 0 {
			box = r
		} else {
			box = dwRect{min(box.left, r.left), min(box.top, r.top), max(box.right, r.right), max(box.bottom, r.bottom)}
		}
	}
	addVector := func(gr *dwGlyphRun, ox, oy float32, runColor [4]float32, palIdx uint16) {
		a, r, ok := e.analyze(gr, ox, oy)
		if !ok {
			return
		}
		mode := uintptr(renderingModeNaturalSymmetric)
		if e.aliased {
			mode = renderingModeAliased
		}
		alpha := e.alpha(a, r, mode)
		release(a)
		if alpha == nil {
			return
		}
		c := runColor
		if palIdx == paletteIndexForeground {
			// Match Cairo/Pango white foreground convention when mixed with
			// palette layers; pure-foreground glyphs fall back to AtlasMask below.
			c = [4]float32{1, 1, 1, 1}
		} else {
			hasPaletteColor = true
		}
		addBox(r)
		ls = append(ls, colorLayer{r: r, alpha: alpha, color: c})
	}

	usedFactory4 := false
	if e.factory4 != 0 {
		const desired = uintptr(glyphImageFormatTrueType | glyphImageFormatCFF | glyphImageFormatCOLR | glyphImageFormatPNG | glyphImageFormatPremultipliedBGRA)
		var layers uintptr
		hr := dwFactory4TranslateColorGlyphRun(e.factory4, dwPoint2F{x: dx, y: 0}, run, 0, desired, measuringModeNatural, 0, 0, &layers)
		if !failed(hr) && layers != 0 {
			usedFactory4 = true
			defer release(layers)
			for {
				var more int32
				if failed(call(layers, colorRunsMoveNext, uintptr(unsafe.Pointer(&more)))) || more == 0 {
					break
				}
				var cr *dwColorGlyphRun1
				if failed(call(layers, colorRuns1GetCurrentRun, uintptr(unsafe.Pointer(&cr)))) || cr == nil {
					break
				}
				switch cr.glyphImageFormat {
				case glyphImageFormatPNG, glyphImageFormatPremultipliedBGRA:
					if b, ok := e.bitmapColorGlyph(&cr.glyphRun, cr.glyphImageFormat, cr.baselineOriginX, cr.baselineOriginY); ok {
						r := dwRect{left: int32(b.left), top: int32(b.top), right: int32(b.left + b.w), bottom: int32(b.top + b.h)}
						hasPaletteColor = true
						addBox(r)
						ls = append(ls, colorLayer{r: r, rgba: b.pix})
					}
				default:
					addVector(&cr.glyphRun, cr.baselineOriginX, cr.baselineOriginY, cr.runColor, cr.paletteIndex)
				}
			}
		} else if uint32(hr) == errNoColor {
			return bitmap{}, false
		}
	}
	if !usedFactory4 {
		if e.factory2 == 0 {
			return bitmap{}, false
		}
		var layers uintptr
		hr := dwTranslateColorGlyphRun(e.factory2, dx, 0, run, 0, measuringModeNatural, 0, 0, &layers)
		if failed(hr) || layers == 0 {
			return bitmap{}, false
		}
		defer release(layers)
		for {
			var more int32
			if failed(call(layers, colorRunsMoveNext, uintptr(unsafe.Pointer(&more)))) || more == 0 {
				break
			}
			var cr *dwColorGlyphRun
			if failed(call(layers, colorRunsGetCurrentRun, uintptr(unsafe.Pointer(&cr)))) || cr == nil {
				break
			}
			addVector(&cr.glyphRun, cr.baselineOriginX, cr.baselineOriginY, cr.runColor, cr.paletteIndex)
		}
	}
	if len(ls) == 0 {
		return bitmap{}, true
	}
	if !hasPaletteColor {
		// Every layer used paletteIndexForeground (0xFFFF): fall through to
		// monochrome AtlasMask so the renderer tints it with exact foreground color.
		return bitmap{}, false
	}
	w, h := int(box.right-box.left), int(box.bottom-box.top)
	if w <= 0 || h <= 0 || w > 2048 || h > 2048 {
		return bitmap{}, false
	}
	pix := make([]byte, 4*w*h)
	for _, l := range ls {
		lw := int(l.r.right - l.r.left)
		lh := int(l.r.bottom - l.r.top)
		if l.rgba != nil {
			for y := range lh {
				row := (y+int(l.r.top-box.top))*w + int(l.r.left-box.left)
				for x := range lw {
					s := l.rgba[4*(y*lw+x):]
					sa := float32(s[3]) / 255
					if sa == 0 {
						continue
					}
					p := pix[4*(row+x):]
					inv := 1 - sa
					p[0] = uint8(min(float32(s[0])+float32(p[0])*inv+0.5, 255))
					p[1] = uint8(min(float32(s[1])+float32(p[1])*inv+0.5, 255))
					p[2] = uint8(min(float32(s[2])+float32(p[2])*inv+0.5, 255))
					p[3] = uint8(min(float32(s[3])+float32(p[3])*inv+0.5, 255))
				}
			}
			continue
		}
		for y := range lh {
			row := (y+int(l.r.top-box.top))*w + int(l.r.left-box.left)
			for x := range lw {
				cov := float32(l.alpha[y*lw+x]) / 255 * l.color[3]
				if cov == 0 {
					continue
				}
				p := pix[4*(row+x):]
				for c := range 3 {
					p[c] = uint8(min(l.color[c]*cov*255+float32(p[c])*(1-cov)+0.5, 255))
				}
				p[3] = uint8(min(cov*255+float32(p[3])*(1-cov)+0.5, 255))
			}
		}
	}
	return bitmap{left: int(box.left), top: int(box.top), w: w, h: h, pix: pix, color: true}, true
}

// bitmapColorGlyph extracts and scales a CBDT/SBIX PNG or premultiplied BGRA
// color glyph bitmap via IDWriteFontFace4::GetGlyphImageData.
func (e *dwrite) bitmapColorGlyph(run *dwGlyphRun, format uint32, originX, originY float32) (bitmap, bool) {
	if run == nil || run.fontFace == 0 || run.glyphCount == 0 || run.glyphIndices == nil {
		return bitmap{}, false
	}
	f4 := queryInterface(run.fontFace, &iidIDWriteFontFace4)
	if f4 == 0 {
		return bitmap{}, false
	}
	defer release(f4)
	ppem := uint32(max(math.Round(float64(run.fontEmSize)), 1))
	var gd dwGlyphImageData
	var ctx uintptr
	if failed(call(f4, face4GetGlyphImageData, uintptr(*run.glyphIndices), uintptr(ppem), uintptr(format), uintptr(unsafe.Pointer(&gd)), uintptr(unsafe.Pointer(&ctx)))) {
		return bitmap{}, false
	}
	if ctx != 0 {
		defer call(f4, face4ReleaseGlyphImageData, ctx)
	}
	if gd.imageData == 0 || gd.imageDataSize == 0 {
		return bitmap{}, false
	}
	raw := unsafe.Slice((*byte)(ptr(gd.imageData)), int(gd.imageDataSize))
	var srcRGBA []byte
	var srcW, srcH int
	switch format {
	case glyphImageFormatPNG:
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return bitmap{}, false
		}
		b := img.Bounds()
		srcW, srcH = b.Dx(), b.Dy()
		if srcW <= 0 || srcH <= 0 || srcW > 4096 || srcH > 4096 {
			return bitmap{}, false
		}
		srcRGBA = imageToPremulRGBA(img)
	case glyphImageFormatPremultipliedBGRA:
		srcW, srcH = int(gd.pixelWidth), int(gd.pixelHeight)
		if srcW <= 0 || srcH <= 0 || srcW > 4096 || srcH > 4096 || len(raw) < srcW*srcH*4 {
			return bitmap{}, false
		}
		srcRGBA = make([]byte, srcW*srcH*4)
		for i := range srcW * srcH {
			srcRGBA[4*i+0] = raw[4*i+2]
			srcRGBA[4*i+1] = raw[4*i+1]
			srcRGBA[4*i+2] = raw[4*i+0]
			srcRGBA[4*i+3] = raw[4*i+3]
		}
	default:
		return bitmap{}, false
	}
	scale := float64(1)
	if gd.pixelsPerEm > 0 && run.fontEmSize > 0 {
		scale = float64(run.fontEmSize) / float64(gd.pixelsPerEm)
	}
	dstW := max(int(math.Round(float64(srcW)*scale)), 1)
	dstH := max(int(math.Round(float64(srcH)*scale)), 1)
	if dstW > 2048 || dstH > 2048 {
		return bitmap{}, false
	}
	outRGBA := srcRGBA
	if dstW != srcW || dstH != srcH {
		outRGBA = resizePremulRGBA(srcRGBA, srcW, srcH, dstW, dstH)
	}
	left := int(math.Round(float64(originX) - float64(gd.horizontalLeftOriginX)*scale))
	top := int(math.Round(float64(originY) - float64(gd.horizontalLeftOriginY)*scale))
	return bitmap{left: left, top: top, w: dstW, h: dstH, pix: outRGBA, color: true}, true
}

func imageToPremulRGBA(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, 4*w*h)
	switch im := img.(type) {
	case *image.RGBA:
		for y := range h {
			off := (y+b.Min.Y-im.Rect.Min.Y)*im.Stride + (b.Min.X-im.Rect.Min.X)*4
			copy(out[y*4*w:(y+1)*4*w], im.Pix[off:off+4*w])
		}
	case *image.NRGBA:
		for y := range h {
			off := (y+b.Min.Y-im.Rect.Min.Y)*im.Stride + (b.Min.X-im.Rect.Min.X)*4
			for x := range w {
				s := im.Pix[off+4*x:]
				d := out[4*(y*w+x):]
				a := uint32(s[3])
				d[0] = uint8((uint32(s[0])*a + 127) / 255)
				d[1] = uint8((uint32(s[1])*a + 127) / 255)
				d[2] = uint8((uint32(s[2])*a + 127) / 255)
				d[3] = s[3]
			}
		}
	default:
		for y := range h {
			for x := range w {
				r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
				d := out[4*(y*w+x):]
				d[0] = uint8(r >> 8)
				d[1] = uint8(g >> 8)
				d[2] = uint8(bl >> 8)
				d[3] = uint8(a >> 8)
			}
		}
	}
	return out
}

func resizePremulRGBA(src []byte, sw, sh, dw, dh int) []byte {
	dst := make([]byte, 4*dw*dh)
	sxScale := float64(sw) / float64(dw)
	syScale := float64(sh) / float64(dh)
	for y := range dh {
		fy := (float64(y)+0.5)*syScale - 0.5
		y0 := max(int(math.Floor(fy)), 0)
		y1 := min(y0+1, sh-1)
		wy := fy - float64(y0)
		if wy < 0 {
			wy = 0
		}
		for x := range dw {
			fx := (float64(x)+0.5)*sxScale - 0.5
			x0 := max(int(math.Floor(fx)), 0)
			x1 := min(x0+1, sw-1)
			wx := fx - float64(x0)
			if wx < 0 {
				wx = 0
			}
			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy
			p00 := src[4*(y0*sw+x0):]
			p10 := src[4*(y0*sw+x1):]
			p01 := src[4*(y1*sw+x0):]
			p11 := src[4*(y1*sw+x1):]
			d := dst[4*(y*dw+x):]
			for c := range 4 {
				v := float64(p00[c])*w00 + float64(p10[c])*w10 + float64(p01[c])*w01 + float64(p11[c])*w11
				d[c] = uint8(min(max(v+0.5, 0), 255))
			}
		}
	}
	return dst
}
