//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	gtfont "github.com/go-text/typesetting/font"
	gtot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Pure-Go vector font stack (go-text/typesetting + x/image/vector).
// Zero C/GTK/GLib/GIO/Pango dependencies; natively supports TTF, OTF, TTC,
// and CFF2 variable fonts (e.g. NotoSansCJK-VF.otf.ttc) via Fontconfig fallback.
const (
	chromeFontSizeBody    = 13.0
	chromeFontSizeSmall   = 11.5
	chromeLineHeightBody  = 20
	chromeLineHeightSmall = 18

	// Baseline positioning ratios relative to font size (em).
	// Optical center of both CJK ideographs (~+0.38em) and Latin capitals
	// (~+0.36em) sits ~0.365em above the baseline.
	chromeBaselineTopRatio    = 0.86
	chromeBaselineCenterRatio = 0.365
	chromeSingleLineHeightEm  = 1.15

	// Fallback bitmap font (basicfont.Face7x13) baseline offsets in DIP.
	chromeFallbackBaselineTop    = 13
	chromeFallbackBaselineCenter = 4

	// Stem-contrast gamma darkening applied to antialiased vector glyph masks.
	chromeGlyphGamma = 0.82

	chromeGlyphCacheInit    = 256
	chromeGlyphCacheLimit   = 4096
	chromeRuneCacheLimit    = 4096
	chromeMaxGlyphDim       = 512
	chromeMaxFontCandidates = 24
	chromeDefaultUpem       = 1000.0
	chromeVarWeightRegular  = 400
	chromeQuarterPxScale    = 4.0
	chromeFontCmdTimeout    = 750 * time.Millisecond
)

type chromeFontSpec struct {
	path     string
	ttcIndex int
}

type resolvedGlyph struct {
	faceIdx  int
	face     *gtfont.Face
	gid      gtfont.GID
	advPerEm float64 // HorizontalAdvance(gid) / faceUpem(face)
	valid    bool
}

type cachedGlyph struct {
	mask []byte
	w, h int
	ox   int // pixel offset from pen X
	oy   int // pixel offset from baseline Y
	adv  float64
}

type glyphCacheKey struct {
	faceIdx int
	gid     gtfont.GID
	sizeQPx int // rounded quarter-pixels (sizePx * 4)
}

type chromeFontStack struct {
	mu         sync.Mutex
	listed     bool
	probing    bool
	probeDone  chan struct{}
	loading    bool
	loadDone   chan struct{}
	noFonts    bool
	candidates []chromeFontSpec
	nextIdx    int
	faces      []*gtfont.Face
	ascii      [128]resolvedGlyph
	runeCache  map[rune]resolvedGlyph
	glyphCache map[glyphCacheKey]*cachedGlyph

	matchFn    func(ctx context.Context, pattern string) ([]byte, error) // test hook; nil uses fc-match
	cmdTimeout time.Duration                                             // test hook; 0 uses chromeFontCmdTimeout
}

var (
	chromeFonts   chromeFontStack
	glyphGammaLUT = func() [256]byte {
		var lut [256]byte
		for i := range 256 {
			lut[i] = uint8(math.Round(math.Pow(float64(i)/255.0, chromeGlyphGamma) * 255.0))
		}
		return lut
	}()
	fallbackFontPaths = [...]string{
		"/usr/share/fonts/TTF/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/noto/NotoSans-Regular.ttf",
		"/usr/share/fonts/gnu-free/FreeSans.ttf",
	}
)

// Warmup probes Fontconfig candidates and preloads the primary vector face off
// the UI main thread so chrome layout/rendering avoids cold subprocess and disk I/O.
func (s *chromeFontStack) Warmup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noFonts {
		return
	}
	s.ensureCandidatesUnlocking()
	if len(s.faces) == 0 {
		s.loadNextFaceUnlocking()
	}
}

func (s *chromeFontStack) matchPattern(ctx context.Context, pattern string) ([]byte, error) {
	if s.matchFn != nil {
		return s.matchFn(ctx, pattern)
	}
	return exec.CommandContext(ctx, "fc-match", "-s", "-f", "%{file}\t%{index}\n", pattern).Output()
}

// ensureCandidatesUnlocking discovers Fontconfig candidates with s.mu released
// around bounded fc-match subprocesses, deduplicating concurrent probes.
// Caller must hold s.mu; s.mu is held on return.
func (s *chromeFontStack) ensureCandidatesUnlocking() {
	for {
		if s.listed {
			return
		}
		if s.probing {
			done := s.probeDone
			s.mu.Unlock()
			<-done
			s.mu.Lock()
			continue
		}
		done := make(chan struct{})
		s.probing = true
		s.probeDone = done
		timeout := s.cmdTimeout
		if timeout <= 0 {
			timeout = chromeFontCmdTimeout
		}
		s.mu.Unlock()

		// Query Fontconfig for Latin primary and CJK fallback lists concurrently
		// with a bounded deadline so a hung fc-match cannot block indefinitely.
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		patterns := [2]string{"sans-serif", "sans-serif:lang=zh"}
		var outputs [2][]byte
		var wg sync.WaitGroup
		for i, pat := range patterns {
			wg.Add(1)
			go func(idx int, pattern string) {
				defer wg.Done()
				if out, err := s.matchPattern(ctx, pattern); err == nil {
					outputs[idx] = out
				}
			}(i, pat)
		}
		wg.Wait()
		cancel()

		seen := make(map[chromeFontSpec]struct{})
		var candidates []chromeFontSpec
		add := func(path string, idx int) {
			path = strings.TrimSpace(path)
			if path == "" {
				return
			}
			spec := chromeFontSpec{path: path, ttcIndex: idx & 0xFFFF}
			if _, dup := seen[spec]; dup {
				return
			}
			seen[spec] = struct{}{}
			candidates = append(candidates, spec)
		}
		for _, out := range outputs {
			if len(out) == 0 {
				continue
			}
			for line := range strings.SplitSeq(string(out), "\n") {
				if line == "" {
					continue
				}
				path, idxStr, _ := strings.Cut(line, "\t")
				idx, _ := strconv.Atoi(strings.TrimSpace(idxStr))
				add(path, idx)
				if len(candidates) >= chromeMaxFontCandidates {
					break
				}
			}
		}
		for _, fallback := range fallbackFontPaths {
			add(fallback, 0)
		}

		s.mu.Lock()
		if s.glyphCache == nil {
			s.glyphCache = make(map[glyphCacheKey]*cachedGlyph, chromeGlyphCacheInit)
		}
		if s.runeCache == nil {
			s.runeCache = make(map[rune]resolvedGlyph, chromeGlyphCacheInit)
		}
		s.candidates = candidates
		s.listed = true
		s.probing = false
		close(done)
		return
	}
}

// loadNextFaceUnlocking serializes font face loading in strict Fontconfig
// priority order while performing disk reads and OpenType parsing without
// holding s.mu. Caller must hold s.mu; s.mu is held on return.
func (s *chromeFontStack) loadNextFaceUnlocking() bool {
	for {
		if s.loading {
			done := s.loadDone
			s.mu.Unlock()
			<-done
			s.mu.Lock()
			// Re-check newly loaded faces before declaring exhaustion.
			return true
		}
		if s.nextIdx >= len(s.candidates) {
			return false
		}
		spec := s.candidates[s.nextIdx]
		s.nextIdx++
		done := make(chan struct{})
		s.loading = true
		s.loadDone = done
		s.mu.Unlock()

		var loaded *gtfont.Face
		if raw, err := os.ReadFile(spec.path); err == nil {
			if loaders, err := gtot.NewLoaders(bytes.NewReader(raw)); err == nil && len(loaders) > 0 {
				idx := spec.ttcIndex
				if idx < 0 || idx >= len(loaders) {
					idx = 0
				}
				if fontObj, err := gtfont.NewFont(loaders[idx]); err == nil && fontObj != nil {
					face := gtfont.NewFace(fontObj)
					face.SetVariations([]gtfont.Variation{
						{Tag: gtot.NewTag('w', 'g', 'h', 't'), Value: chromeVarWeightRegular},
					})
					loaded = face
				}
			}
		}

		s.mu.Lock()
		s.loading = false
		close(done)
		if loaded != nil {
			s.faces = append(s.faces, loaded)
			return true
		}
	}
}

func faceUpem(face *gtfont.Face) float64 {
	if u := float64(face.Upem()); u > 0 {
		return u
	}
	return chromeDefaultUpem
}

func (s *chromeFontStack) cacheRuneLocked(r rune, rg resolvedGlyph) resolvedGlyph {
	if r >= 0 && r < 128 {
		s.ascii[r] = rg
		return rg
	}
	if len(s.runeCache) > chromeRuneCacheLimit {
		clear(s.runeCache)
	}
	s.runeCache[r] = rg
	return rg
}

func (s *chromeFontStack) lookupLocked(r rune) resolvedGlyph {
	if r >= 0 && r < 128 {
		if rg := s.ascii[r]; rg.valid {
			return rg
		}
	} else if rg, hit := s.runeCache[r]; hit {
		return rg
	}
	if s.noFonts {
		return resolvedGlyph{}
	}
	s.ensureCandidatesUnlocking()
	// Re-check caches after unlocking during candidate discovery.
	if r >= 0 && r < 128 {
		if rg := s.ascii[r]; rg.valid {
			return rg
		}
	} else if rg, hit := s.runeCache[r]; hit {
		return rg
	}
	if s.noFonts {
		return resolvedGlyph{}
	}

	fallbackIdx := -1
	var fallbackFace *gtfont.Face
	var fallbackGID gtfont.GID

	check := func(i int, f *gtfont.Face) (gtfont.GID, bool) {
		g, found := f.NominalGlyph(r)
		if !found || g == 0 {
			return 0, false
		}
		if unicode.IsSpace(r) {
			return g, true
		}
		if _, isOutline := f.GlyphData(g).(gtfont.GlyphOutline); isOutline {
			return g, true
		}
		if fallbackFace == nil {
			fallbackIdx, fallbackFace, fallbackGID = i, f, g
		}
		return 0, false
	}

	resolve := func(i int, f *gtfont.Face, g gtfont.GID) resolvedGlyph {
		return s.cacheRuneLocked(r, resolvedGlyph{
			faceIdx:  i,
			face:     f,
			gid:      g,
			advPerEm: float64(f.HorizontalAdvance(g)) / faceUpem(f),
			valid:    true,
		})
	}

	checked := 0
	for {
		for i := checked; i < len(s.faces); i++ {
			if g, hit := check(i, s.faces[i]); hit {
				return resolve(i, s.faces[i], g)
			}
		}
		checked = len(s.faces)
		if !s.loadNextFaceUnlocking() {
			break
		}
	}
	if fallbackFace != nil {
		return resolve(fallbackIdx, fallbackFace, fallbackGID)
	}
	if len(s.faces) > 0 {
		return resolve(0, s.faces[0], 0)
	}
	s.noFonts = true
	return resolvedGlyph{}
}

func (s *chromeFontStack) storeGlyphLocked(key glyphCacheKey, cg *cachedGlyph) *cachedGlyph {
	if len(s.glyphCache) > chromeGlyphCacheLimit {
		clear(s.glyphCache)
	}
	s.glyphCache[key] = cg
	return cg
}

func (s *chromeFontStack) rasterizeLocked(rg resolvedGlyph, sizePx float64) *cachedGlyph {
	key := glyphCacheKey{
		faceIdx: rg.faceIdx,
		gid:     rg.gid,
		sizeQPx: int(math.Round(sizePx * chromeQuarterPxScale)),
	}
	if cg, hit := s.glyphCache[key]; hit {
		return cg
	}
	scale := sizePx / faceUpem(rg.face)
	cg := &cachedGlyph{adv: rg.advPerEm * sizePx}

	outline, isOutline := rg.face.GlyphData(rg.gid).(gtfont.GlyphOutline)
	if !isOutline || len(outline.Segments) == 0 {
		return s.storeGlyphLocked(key, cg)
	}

	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, seg := range outline.Segments {
		for _, pt := range seg.ArgsSlice() {
			x, y := float64(pt.X)*scale, -float64(pt.Y)*scale
			minX, maxX = min(minX, x), max(maxX, x)
			minY, maxY = min(minY, y), max(maxY, y)
		}
	}
	if math.IsInf(minX, 1) || maxX <= minX || maxY <= minY {
		return s.storeGlyphLocked(key, cg)
	}

	x0, y0 := int(math.Floor(minX))-1, int(math.Floor(minY))-1
	w, h := int(math.Ceil(maxX))+1-x0, int(math.Ceil(maxY))+1-y0
	if w <= 0 || h <= 0 || w > chromeMaxGlyphDim || h > chromeMaxGlyphDim {
		return s.storeGlyphLocked(key, cg)
	}

	ras := vector.NewRasterizer(w, h)
	scale32, fx0, fy0 := float32(scale), float32(x0), float32(y0)
	tx := func(x float32) float32 { return x*scale32 - fx0 }
	ty := func(y float32) float32 { return -y*scale32 - fy0 }
	hasContour := false
	for _, seg := range outline.Segments {
		a := seg.Args
		switch seg.Op {
		case gtot.SegmentOpMoveTo:
			if hasContour {
				ras.ClosePath()
			}
			ras.MoveTo(tx(a[0].X), ty(a[0].Y))
			hasContour = true
		case gtot.SegmentOpLineTo:
			ras.LineTo(tx(a[0].X), ty(a[0].Y))
		case gtot.SegmentOpQuadTo:
			ras.QuadTo(tx(a[0].X), ty(a[0].Y), tx(a[1].X), ty(a[1].Y))
		case gtot.SegmentOpCubeTo:
			ras.CubeTo(tx(a[0].X), ty(a[0].Y), tx(a[1].X), ty(a[1].Y), tx(a[2].X), ty(a[2].Y))
		}
	}
	if hasContour {
		ras.ClosePath()
	}

	alphaImg := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(alphaImg, alphaImg.Bounds(), image.Opaque, image.Point{})
	for i, v := range alphaImg.Pix {
		if v > 0 && v < 255 {
			alphaImg.Pix[i] = glyphGammaLUT[v]
		}
	}

	cg.mask, cg.w, cg.h, cg.ox, cg.oy = alphaImg.Pix, w, h, x0, y0
	return s.storeGlyphLocked(key, cg)
}

func chromeTextMetrics(small bool) (sizeDIP float64, lineH int) {
	if small {
		return chromeFontSizeSmall, chromeLineHeightSmall
	}
	return chromeFontSizeBody, chromeLineHeightBody
}

func (s *chromeFontStack) measureEmLocked(text string) (float64, bool) {
	var em float64
	for _, r := range text {
		rg := s.lookupLocked(r)
		if !rg.valid {
			return 0, false
		}
		em += rg.advPerEm
	}
	return em, true
}

func (s *chromeFontStack) measureLine(text string, sizeDIP float64) (int, bool) {
	if text == "" {
		return 0, true
	}
	s.mu.Lock()
	em, ok := s.measureEmLocked(text)
	s.mu.Unlock()
	if !ok {
		return 0, false
	}
	return int(math.Ceil(em * sizeDIP)), true
}

// wrapLinesLinear wraps text in O(N) time under a single lock using cached
// per-rune em advances, returning zero-copy slices of the input text.
func (s *chromeFontStack) wrapLinesLinear(text string, maxWidth int, sizeDIP float64) (lines []string, maxLineW int, ok bool) {
	if text == "" {
		return nil, 0, true
	}
	normalized := text
	if strings.ContainsRune(text, '\r') {
		normalized = strings.ReplaceAll(text, "\r\n", "\n")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if maxWidth <= 0 {
		lines = strings.Split(normalized, "\n")
		for _, l := range lines {
			em, valid := s.measureEmLocked(l)
			if !valid {
				return nil, 0, false
			}
			maxLineW = max(maxLineW, int(math.Ceil(em*sizeDIP)))
		}
		return lines, maxLineW, true
	}

	for para := range strings.SplitSeq(normalized, "\n") {
		if para == "" {
			lines = append(lines, "")
			continue
		}
		lineStart := 0
		lastSpace := -1
		var curEm float64
		for i, r := range para {
			rg := s.lookupLocked(r)
			if !rg.valid {
				return nil, 0, false
			}
			nextEm := curEm + rg.advPerEm
			if i > lineStart && int(math.Ceil(nextEm*sizeDIP)) > maxWidth {
				if lastSpace > lineStart {
					seg := strings.TrimRight(para[lineStart:lastSpace], " ")
					lines = append(lines, seg)
					if segEm, valid := s.measureEmLocked(seg); valid {
						maxLineW = max(maxLineW, int(math.Ceil(segEm*sizeDIP)))
					}
					nextStart := lastSpace + 1
					for nextStart < i && para[nextStart] == ' ' {
						nextStart++
					}
					lineStart = nextStart
					remEm, _ := s.measureEmLocked(para[lineStart:i])
					curEm = remEm + rg.advPerEm
					if r == ' ' && i > lineStart {
						lastSpace = i
					} else {
						lastSpace = -1
					}
				} else {
					lines = append(lines, para[lineStart:i])
					maxLineW = max(maxLineW, int(math.Ceil(curEm*sizeDIP)))
					lineStart = i
					curEm = rg.advPerEm
					lastSpace = -1
				}
			} else {
				if r == ' ' && i > lineStart {
					lastSpace = i
				}
				curEm = nextEm
			}
		}
		if lineStart < len(para) {
			lines = append(lines, para[lineStart:])
			maxLineW = max(maxLineW, int(math.Ceil(curEm*sizeDIP)))
		}
	}
	return lines, maxLineW, true
}

func (s *chromeFontStack) truncateLine(text string, maxWidth int, sizeDIP float64) (string, bool) {
	if text == "" {
		return "", true
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	ellRG := s.lookupLocked('…')
	if !ellRG.valid {
		return "", false
	}
	var totalEm float64
	bestEnd := 0
	for i, r := range text {
		rg := s.lookupLocked(r)
		if !rg.valid {
			return "", false
		}
		if i > 0 && int(math.Ceil((totalEm+ellRG.advPerEm)*sizeDIP)) <= maxWidth {
			bestEnd = i
		}
		totalEm += rg.advPerEm
	}
	if int(math.Ceil(totalEm*sizeDIP)) <= maxWidth {
		return text, true
	}
	if bestEnd == 0 {
		return "…", true
	}
	return text[:bestEnd] + "…", true
}

func (s *chromeFontStack) drawLine(c *bgraCanvas, x int, baseYDIP float64, text string, sizeDIP float64, col color.NRGBA) bool {
	if text == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sizePx := sizeDIP * c.scale
	penX := float64(x) * c.scale
	baseY := int(math.Round(baseYDIP * c.scale))

	for _, r := range text {
		rg := s.lookupLocked(r)
		if !rg.valid {
			return false
		}
		cg := s.rasterizeLocked(rg, sizePx)
		if len(cg.mask) > 0 {
			c.blitMask(int(math.Round(penX))+cg.ox, baseY+cg.oy, cg.w, cg.h, cg.mask, col)
		}
		penX += cg.adv
	}
	return true
}

// bgraDrawTarget adapts bgraCanvas to draw.Image so golang.org/x/image/font.Drawer
// can render basicfont.Face7x13 when no system TrueType/OpenType font is available.
type bgraDrawTarget struct{ c *bgraCanvas }

func (t bgraDrawTarget) ColorModel() color.Model { return color.RGBAModel }
func (t bgraDrawTarget) Bounds() image.Rectangle { return image.Rect(0, 0, t.c.pw, t.c.ph) }
func (t bgraDrawTarget) At(x, y int) color.Color {
	if x < 0 || y < 0 || x >= t.c.pw || y >= t.c.ph {
		return color.RGBA{}
	}
	off := (y*t.c.pw + x) * 4
	return color.RGBA{R: t.c.pix[off+2], G: t.c.pix[off+1], B: t.c.pix[off], A: t.c.pix[off+3]}
}
func (t bgraDrawTarget) Set(x, y int, col color.Color) {
	if x < 0 || y < 0 || x >= t.c.pw || y >= t.c.ph {
		return
	}
	r, g, b, a := col.RGBA()
	off := (y*t.c.pw + x) * 4
	t.c.pix[off], t.c.pix[off+1], t.c.pix[off+2], t.c.pix[off+3] = byte(b>>8), byte(g>>8), byte(r>>8), byte(a>>8)
}

func chromeFace() font.Face { return basicfont.Face7x13 }

func measureText(face font.Face, s string) int { return font.MeasureString(face, s).Ceil() }

func (c *bgraCanvas) drawText(face font.Face, x, baselineY int, s string, col color.NRGBA) {
	d := font.Drawer{
		Dst:  bgraDrawTarget{c},
		Src:  image.NewUniform(col),
		Face: face,
		Dot:  fixed.P(int(math.Round(float64(x)*c.scale)), int(math.Round(float64(baselineY)*c.scale))),
	}
	d.DrawString(s)
}

func measureChromeLine(s string, small bool) int {
	sizeDIP, _ := chromeTextMetrics(small)
	if w, ok := chromeFonts.measureLine(s, sizeDIP); ok {
		return w
	}
	return measureText(chromeFace(), s)
}

// wrapLines breaks text on newlines and wraps paragraphs greedily at word
// boundaries (falling back to rune boundaries for CJK/unbroken runs).
func wrapLines(text string, maxWidth int, measure func(string) int) []string {
	if text == "" {
		return nil
	}
	normalized := text
	if strings.ContainsRune(text, '\r') {
		normalized = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if maxWidth <= 0 {
		return strings.Split(normalized, "\n")
	}
	var lines []string
	for para := range strings.SplitSeq(normalized, "\n") {
		if para == "" {
			lines = append(lines, "")
			continue
		}
		var cur string
		for _, r := range para {
			cand := cur + string(r)
			if cur != "" && measure(cand) > maxWidth {
				if idx := strings.LastIndexByte(cur, ' '); idx > 0 {
					lines = append(lines, strings.TrimRight(cur[:idx], " "))
					cur = strings.TrimLeft(cur[idx+1:], " ") + string(r)
				} else {
					lines = append(lines, cur)
					cur = string(r)
				}
			} else {
				cur = cand
			}
		}
		if cur != "" {
			lines = append(lines, cur)
		}
	}
	return lines
}

func wrapAndMeasureChromeText(s string, maxWidth int, small bool) (lines []string, w, h int) {
	if s == "" {
		return nil, 0, 0
	}
	sizeDIP, lineH := chromeTextMetrics(small)
	var ok bool
	lines, w, ok = chromeFonts.wrapLinesLinear(s, maxWidth, sizeDIP)
	if !ok {
		lines = wrapLines(s, maxWidth, func(line string) int { return measureText(chromeFace(), line) })
		for _, l := range lines {
			w = max(w, measureText(chromeFace(), l))
		}
	}
	if len(lines) <= 1 {
		return lines, w, int(math.Ceil(sizeDIP * chromeSingleLineHeightEm))
	}
	return lines, w, len(lines) * lineH
}

func measureChromeText(s string, maxWidth int, small bool) (w, h int) {
	_, w, h = wrapAndMeasureChromeText(s, maxWidth, small)
	return w, h
}

// truncateChromeText trims s with a trailing ellipsis so it fits within maxWidth DIP.
func truncateChromeText(s string, maxWidth int, small bool) string {
	sizeDIP, _ := chromeTextMetrics(small)
	if out, ok := chromeFonts.truncateLine(s, maxWidth, sizeDIP); ok {
		return out
	}
	if measureText(chromeFace(), s) <= maxWidth {
		return s
	}
	runes := []rune(s)
	lo, hi := 1, len(runes)-1
	best := "…"
	for lo <= hi {
		mid := (lo + hi) / 2
		cand := string(runes[:mid]) + "…"
		if measureText(chromeFace(), cand) <= maxWidth {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func (c *bgraCanvas) drawChromeLines(x, y int, lines []string, small bool, col color.NRGBA) {
	if len(lines) == 0 {
		return
	}
	sizeDIP, lineH := chromeTextMetrics(small)
	cy := y
	for _, l := range lines {
		if !chromeFonts.drawLine(c, x, float64(cy)+sizeDIP*chromeBaselineTopRatio, l, sizeDIP, col) {
			c.drawText(chromeFace(), x, cy+chromeFallbackBaselineTop, l, col)
		}
		cy += lineH
	}
}

func (c *bgraCanvas) drawChromeText(x, y, maxWidth int, s string, small bool, col color.NRGBA) {
	if s == "" {
		return
	}
	lines, _, _ := wrapAndMeasureChromeText(s, maxWidth, small)
	c.drawChromeLines(x, y, lines, small, col)
}

func (c *bgraCanvas) drawChromeTextCentered(x int, centerY float64, s string, small bool, col color.NRGBA) {
	if s == "" {
		return
	}
	sizeDIP, _ := chromeTextMetrics(small)
	if !chromeFonts.drawLine(c, x, centerY+sizeDIP*chromeBaselineCenterRatio, s, sizeDIP, col) {
		c.drawText(chromeFace(), x, int(math.Round(centerY+chromeFallbackBaselineCenter)), s, col)
	}
}
