package text

import (
	"bytes"
	"cmp"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/scene"
)

var errEngineClosed = errors.New("text: system engine closed")

// Antialias selects font antialiasing for engines that accept desktop rendering settings.
type Antialias uint8

const (
	AntialiasDefault Antialias = iota
	AntialiasNone
	AntialiasGray
	AntialiasSubpixel
)

// Hinting selects font hinting strength for engines that accept desktop rendering settings.
type Hinting uint8

const (
	HintingDefault Hinting = iota
	HintingNone
	HintingSlight
	HintingMedium
	HintingFull
)

// SubpixelOrder selects the physical LCD subpixel layout for subpixel antialiasing.
type SubpixelOrder uint8

const (
	SubpixelDefault SubpixelOrder = iota
	SubpixelRGB
	SubpixelBGR
	SubpixelVRGB
	SubpixelVBGR
)

// FontRendering holds typed rasterization preferences passed to System.SetFontRendering.
type FontRendering struct {
	Antialias Antialias
	Hinting   Hinting
	Subpixels SubpixelOrder
}

type engineBox struct {
	e          engine
	concurrent bool
}

// System lays out text and rasterizes glyphs with the system's own text
// engine. Use Shared.
type System struct {
	mu               sync.Mutex // guards layouts, fonts, shaping scratch, and decoration metrics (always lock before pool.mu)
	eng              engine
	concurrentRaster bool // initialized before engReady.Store(true)
	engReady         atomic.Bool
	engBox           atomic.Pointer[engineBox]
	closed           atomic.Bool
	lockedLayout     bool // protected by pool.mu across Lock/Unlock for non-concurrent engines
	// uiFamily is the family system-ui stands for where the engine does
	// not know it (SetUIFamily), and rendering the desktop's settings for
	// rasterizing text, if the app gave them (SetFontRendering).
	uiFamily     string
	rendering    FontRendering
	hasRendering bool
	// families are the system's font families as FontFamilies last listed
	// them, while listed; RegisterFont forgets them, counting familiesGen.
	families    []FontFamily
	listed      bool
	familiesGen uint64
	// lang is the language of texts whose style names none (SetLanguage).
	lang string
	// apart is a System New made, which takes the app's fonts
	// (RegisterAppFont) itself: appFonts of them so far.
	apart           bool
	sharedPool      bool
	hasPrivateFonts bool
	id              uint64
	appFonts        int
	privateGen      atomic.Uint64
	appFontGen      atomic.Uint32
	renderingKey    atomic.Uint32
	subpixel        atomic.Bool
	hasWorkers      atomic.Bool
	// closer has the engine of a System New made close once the System is
	// unreachable (closeWhenUnreachable), so that apps that make none do
	// not link closing engines; closeNow closes it at once instead
	// (CloseEngine).
	closer   func(s *System)
	closeNow func()
	// fonts caches the font of each style.
	fonts map[Style]*Font

	// Layouts are kept by recency within a memory budget, not by how
	// many frames a scrolling window has drawn.
	layouts        map[layoutKey]*cached
	oldest, newest *cached
	layoutBytes    int
	frame          uint64
	layoutTTL      uint64
	// made counts the layouts made (LayoutsMade), and gen the times the
	// system forgot its layouts (Generation).
	made, gen  uint64
	fontUseSeq atomic.Uint64

	// Fonts and glyph/shape atlases live in pool so multiple Systems (windows,
	// flyouts) on one GPU device can share warm glyph and color atlas pages.
	pool *atlasPool
	// maskAtlas, shapeAtlas, and colorAtlas expose the pool's paged atlases.
	maskAtlas, shapeAtlas, colorAtlas *atlas.PagedAtlas
	// Buffers layouts reuse: the first runes of clusters (line), and the
	// advances and text of a line ending with an ellipsis (ellipsize).
	starts     []int
	advances   []float32
	ellipsized []rune
	// marks caches the width of the ellipsis of each style.
	marks map[markKey]float32

	workerMu        sync.Mutex
	batchRunMu      sync.Mutex
	workers         []*System
	batchWorkers    []*System
	batchMisses     []Params
	batchMissHashes []uint64
	batchMissSeen   map[uint64]int
	batchResults    []*cached
	batchBuckets    [][]int
}

type markKey struct {
	style Style
	mark  string // Params.Ellipsis
	rtl   bool
	// space keys the advance of a space of the style instead (tabStop).
	space bool
}

// cached is a layout, with room for one line, as most layouts have, and
// the frame that used it last.
type cached struct {
	layout     Layout
	line       [1]Line
	used       uint64
	bytes      int
	prev, next *cached
}

var (
	nextSystemID       atomic.Uint64
	nextPrivateFaceGen atomic.Uint64
)

func packFontRendering(has bool, r FontRendering) uint32 {
	if !has {
		return 0
	}
	return (1 << 24) | uint32(r.Antialias) | (uint32(r.Hinting) << 8) | (uint32(r.Subpixels) << 16)
}

func (s *System) faceScope() faceScope {
	if s == nil {
		return faceScope{}
	}
	return faceScope{
		privateGen:   s.privateGen.Load(),
		appFontGen:   s.appFontGen.Load(),
		renderingKey: s.renderingKey.Load(),
	}
}

func (s *System) faceKey(f *Font) (uint32, uint8, *Font) {
	if s == nil || s.pool == nil {
		if f == nil {
			return 0, 0, nil
		}
		return 0, faceFlagsOf(f), f
	}
	return s.pool.faceKeyWith(f, s.faceScope())
}

var shared = sync.OnceValue(newSystem)

func newSystem() *System {
	return newSystemWithPool(nil)
}

func newSystemWithPool(pool *atlasPool) *System {
	sharedPool := pool != nil
	if pool == nil {
		pool = newAtlasPool(atlasPoolOptions{})
	}
	return &System{
		id:         nextSystemID.Add(1),
		sharedPool: sharedPool,
		fonts:      map[Style]*Font{},
		layouts:    map[layoutKey]*cached{},
		marks:      map[markKey]float32{},
		pool:       pool,
		maskAtlas:  pool.Mask,
		shapeAtlas: pool.Shape,
		colorAtlas: pool.Color,
	}
}

// Pool returns the atlasPool backing this System's glyph, shape, and color sheets.
func (s *System) poolPtr() *atlasPool {
	if s == nil {
		return nil
	}
	return s.pool
}

// Pin pins the page holding g against eviction and shrink until Unpin is called
// a matching number of times.
func (s *System) pin(g glyphImg) bool {
	if s == nil || s.pool == nil {
		return false
	}
	return s.pool.Pin(g)
}

// Unpin decrements the pin count on the page holding g.
func (s *System) unpin(g glyphImg) bool {
	if s == nil || s.pool == nil {
		return false
	}
	return s.pool.Unpin(g)
}

// Shared returns the process-wide text system.
func Shared() *System { return shared() }

// New returns a text system apart from the shared one with an isolated atlasPool.
func New() *System {
	s := newSystemWithPool(nil)
	s.apart = true
	s.closer = closeWhenUnreachable
	return s
}

// newWithOptions returns a text system with an owned isolated atlasPool configured by opts.
func newWithOptions(opts atlasPoolOptions) *System {
	s := newSystemWithPool(newAtlasPool(opts))
	s.sharedPool = false
	s.apart = true
	s.closer = closeWhenUnreachable
	return s
}

// newWithPool returns a text system with its own layout caches that shares pool's
// glyph, shape, and color atlas pages with other Systems on the same GPU device.
func newWithPool(pool *atlasPool) *System {
	s := newSystemWithPool(pool)
	s.apart = true
	s.closer = closeWhenUnreachable
	return s
}

// reuse readies an isolated System created by New for reuse by another window or test.
func (s *System) reuse() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	if s.lang != "" {
		s.lang = ""
		s.gen++
		s.clearLayouts()
		clear(s.marks)
	}
	if k, ok := s.eng.(shapingKeeper); ok {
		k.releaseShaping()
	}
	s.frame += liveLayoutFrames
	if !s.sharedPool {
		s.pool.mu.Lock()
		s.pool.resetAllLocked()
		s.maskAtlas, s.shapeAtlas, s.colorAtlas = s.pool.Mask, s.pool.Shape, s.pool.Color
		s.pool.mu.Unlock()
	} else {
		s.lang = ""
		clear(s.fonts)
	}
}

// appFonts are the fonts the app registered for all its text
// (RegisterAppFont), which each System New makes takes in turn, each
// once: register serializes RegisterAppFont, which leaves out a font
// already there.
var appFonts struct {
	mu       sync.Mutex
	register sync.Mutex
	fonts    []appFontData
}

type appFontData struct {
	data   []byte
	family string
}

// RegisterAppFont registers a font in Shared, as its RegisterFont does,
// and in every isolated System created by New before its next layout.
//
// Registering the same data under the same family again is a no-op so
// repeated registrations across test runs do not duplicate font entries.
// The data is kept, and must not change afterwards.
func RegisterAppFont(data []byte, family string) error {
	appFonts.register.Lock()
	defer appFonts.register.Unlock()
	if hasAppFont(data, family) {
		return nil
	}
	if err := Shared().RegisterFont(data, family); err != nil {
		return err
	}
	appFonts.mu.Lock()
	appFonts.fonts = append(appFonts.fonts, appFontData{data, family})
	appFonts.mu.Unlock()
	return nil
}

// hasAppFont reports whether the app registered data under family
// already (RegisterAppFont).
func hasAppFont(data []byte, family string) bool {
	appFonts.mu.Lock()
	defer appFonts.mu.Unlock()
	return slices.ContainsFunc(appFonts.fonts, func(f appFontData) bool {
		return f.family == family && bytes.Equal(f.data, data)
	})
}

// takeAppFonts registers in a System New made the app's fonts registered
// since it last looked (RegisterAppFont). s.mu is held.
func (s *System) takeAppFonts() {
	if !s.apart || s.closed.Load() {
		return
	}
	appFonts.mu.Lock()
	fonts := appFonts.fonts[s.appFonts:]
	s.appFonts = len(appFonts.fonts)
	appFonts.mu.Unlock()
	if len(fonts) == 0 {
		return
	}
	eng := s.engine()
	if eng == nil {
		return
	}
	for _, f := range fonts {
		// Shared's engine read it already.
		_ = eng.register(f.data, f.family)
	}
	s.appFontGen.Store(uint32(s.appFonts))
	s.fontsChanged()
}

// engine starts the system's text engine on first use. s.mu must be held.
// Returns nil after CloseEngine.
func (s *System) engine() engine {
	if s.closed.Load() {
		return nil
	}
	if s.eng == nil {
		s.start(newEngine())
	} else if !s.engReady.Load() {
		s.concurrentRaster = isConcurrentRaster(s.eng)
		s.engBox.Store(&engineBox{e: s.eng, concurrent: s.concurrentRaster})
		s.engReady.Store(true)
	}
	return s.eng
}

// ensureEngineBox initializes s.eng if needed without requiring callers to hold s.mu.
// Returns nil after CloseEngine. Must never be called while holding pool.mu.
func (s *System) ensureEngineBox() *engineBox {
	if s == nil || s.closed.Load() {
		return nil
	}
	if box := s.engBox.Load(); box != nil {
		return box
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return nil
	}
	if s.engine() == nil {
		return nil
	}
	return s.engBox.Load()
}

// ensureEngine initializes s.eng if needed without requiring callers to hold s.mu.
// Returns nil after CloseEngine. Must never be called while holding pool.mu.
func (s *System) ensureEngine() engine {
	box := s.ensureEngineBox()
	if box == nil {
		return nil
	}
	return box.e
}

// activeEngineLocked returns the live engine while the caller holds s.mu or s.pool.mu.
// Returns nil if s is closed or no engine is active.
func (s *System) activeEngineLocked() engine {
	if s == nil || s.closed.Load() {
		return nil
	}
	if box := s.engBox.Load(); box != nil {
		return box.e
	}
	return nil
}

// start makes e the system's engine. The engine of a System New made
// closes once the System is unreachable (closer); Shared's lives as long
// as the process. s.mu must be held.
func (s *System) start(e engine) {
	s.eng = e
	s.concurrentRaster = isConcurrentRaster(e)
	if s.closer != nil {
		s.closer(s)
	}
	if u, ok := e.(uiFamilySetter); ok {
		u.setUIFamily(s.uiFamily)
	}
	if f, ok := e.(fontRenderer); ok && s.hasRendering {
		f.setFontRendering(s.rendering)
		_, sub := e.textParams()
		s.subpixel.Store(sub)
	}
	s.engBox.Store(&engineBox{e: e, concurrent: s.concurrentRaster})
	s.engReady.Store(true)
}

// maxFonts is how many Fonts an engine keeps before the System lets them
// go: a Font holds a font of the system at one size.
const maxFonts = 512

// fontForgetter is an engine whose Fonts the System lets go of when they
// are many. forgetFonts forgets the Fonts made so far without releasing
// their native fonts, which layouts kept elsewhere may still draw with;
// releaseFonts releases those of the Fonts nothing refers to anymore
// (nativeFonts).
type fontForgetter interface {
	fontCount() int
	forgetFonts()
	releaseFonts()
}

// engineCloser is an engine holding OS resources (such as Pango font maps)
// that an isolated System created by New releases once unreachable. close
// runs on a runtime cleanup goroutine when nothing uses the engine anymore;
// the engine must not refer to its System. Layouts kept elsewhere may still
// hold its Fonts (nativeFonts.closeFonts).
type engineCloser interface{ close() }

// closeWhenUnreachable has the engine of s closed once s is unreachable.
func closeWhenUnreachable(s *System) {
	if c, ok := s.eng.(engineCloser); ok {
		left := runtime.AddCleanup(s, closeEngine, c)
		s.closeNow = func() {
			left.Stop()
			closeEngine(c)
		}
	}
}

// Close releases the native text engine of an isolated System created by New.
// Calling Close on Shared() is a safe no-op.
func (s *System) Close() {
	s.closeEngine()
}

// closeEngine closes the engine of an isolated System created by New
// immediately on the caller's goroutine instead of waiting for garbage
// collection cleanup. Calling closeEngine on Shared() is a safe no-op.
func (s *System) closeEngine() {
	if s == nil || !s.apart {
		return
	}
	s.mu.Lock()
	if s.pool != nil {
		s.pool.mu.Lock()
	}
	s.closed.Store(true)
	s.engBox.Store(nil)
	s.engReady.Store(false)
	f := s.closeNow
	s.closeNow = nil
	if f != nil {
		f()
	}
	s.eng = nil
	if s.pool != nil {
		s.pool.mu.Unlock()
	}
	s.mu.Unlock()
	s.closeWorkers()
}

// closeEngine closes an engine whose System is unreachable, one engine at
// a time (closing).
func closeEngine(e engineCloser) {
	closing.Lock()
	defer closing.Unlock()
	e.close()
}

// shapingKeeper is an engine that keeps what shaping a text took across
// frames: endFrame runs after each frame, and releaseShaping as windows go
// idle.
type shapingKeeper interface {
	endFrame()
	releaseShaping()
}

// uiFamilySetter is an engine that takes the family of the desktop's
// interface font from the app.
type uiFamilySetter interface{ setUIFamily(family string) }

// fontRenderer is an engine that takes the desktop's settings for
// rasterizing text from the app.
type fontRenderer interface {
	setFontRendering(r FontRendering)
}

// SetFontRendering sets how text is rasterized where the system's text
// stack does not know the desktop's settings (such as Pango on Linux).
// Zero values select the engine default. Other engines ignore it.
func (s *System) SetFontRendering(antialias Antialias, hinting Hinting, subpixels SubpixelOrder) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	r := FontRendering{Antialias: antialias, Hinting: hinting, Subpixels: subpixels}
	if s.hasRendering && s.rendering == r {
		return
	}
	s.rendering = r
	s.hasRendering = true
	s.renderingKey.Store(packFontRendering(true, r))
	// An engine started already takes them now, and forgets what it drew.
	if f, ok := s.eng.(fontRenderer); ok {
		f.setFontRendering(r)
		_, sub := s.eng.textParams()
		s.subpixel.Store(sub)
		s.gen++
		clear(s.fonts)
		s.clearLayouts()
		clear(s.marks)
		if !s.sharedPool && s.pool != nil {
			s.pool.mu.Lock()
			if s.pool.Mask != nil {
				s.pool.Mask.ForceReset()
			}
			if s.pool.Color != nil {
				s.pool.Color.ForceReset()
			}
			clear(s.pool.glyphs)
			s.pool.blankGlyphs = 0
			clear(s.pool.places)
			clear(s.pool.runs)
			s.pool.forgetLeftOutKind(scene.AtlasMask)
			s.pool.forgetLeftOutKind(scene.AtlasColor)
			s.pool.mu.Unlock()
		}
	}
}

// SetUIFamily sets the family "system-ui" stands for where the system's
// text stack does not know the desktop's interface font, as Pango on
// Linux, which finds fontconfig's default sans-serif. Other engines ignore
// it.
func (s *System) SetUIFamily(family string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() || family == s.uiFamily {
		return
	}
	s.uiFamily = family
	// An engine started already takes it now, and forgets what it found.
	if u, ok := s.eng.(uiFamilySetter); ok {
		u.setUIFamily(family)
		s.gen++
		clear(s.fonts)
		s.clearLayouts()
		clear(s.marks)
	}
}

// SetLanguage sets the language of the texts whose Style names none, a
// BCP 47 tag, or "" for none: the system's text stack then picks glyphs
// and fallback fonts as it does by default, by the user's settings. The
// ui package sets the language the app shows. The layouts made before are
// made anew (Generation).
func (s *System) SetLanguage(tag string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() || tag == s.lang {
		return
	}
	s.lang = tag
	s.gen++
	s.clearLayouts()
	clear(s.marks)
}

// Language returns the language SetLanguage set.
func (s *System) Language() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lang
}

// SetLayoutTTL configures an optional idle frame TTL for cached layouts in s.
// Zero (the default) disables frame-count expiry so retained layouts rely on
// memory budgets and explicit ReleaseShaping/Forget calls.
func (s *System) SetLayoutTTL(frames uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.layoutTTL = frames
}

// RegisterFont adds a TrueType or OpenType font (or collection) to the
// fonts text can use, under family, or the font's own family name when
// family is empty.
func (s *System) RegisterFont(data []byte, family string) error {
	if s == nil {
		return errEngineClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	eng := s.engine()
	if eng == nil {
		return errEngineClosed
	}
	if err := eng.register(data, family); err != nil {
		return err
	}
	s.hasPrivateFonts = true
	s.privateGen.Store(nextPrivateFaceGen.Add(1))
	s.fontsChanged()
	return nil
}

// fontsChanged forgets what the fonts registered so far made. s.mu is
// held.
func (s *System) fontsChanged() {
	// The system's families may hold the app's under their own names.
	s.families, s.listed = nil, false
	s.familiesGen++
	s.gen++
	clear(s.fonts)
	s.clearLayouts()
	clear(s.marks)
}

// A FontFamily is a font family text can use.
type FontFamily struct {
	Name string
	// Monospaced is whether its regular font gives every character the
	// same advance.
	Monospaced bool
	// Registered is whether the app registered it (RegisterFont).
	Registered bool
}

// FontFamilies lists the families text can use: the app's registered ones
// first, under the names it gave them, or their own when it gave none,
// then the system's, each once and sorted without regard to case. The
// system's are listed once, outside the lock, and kept until RegisterFont.
func (s *System) FontFamilies() []FontFamily {
	if s == nil || s.closed.Load() {
		return nil
	}
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return nil
	}
	s.takeAppFonts()
	eng := s.engine()
	if eng == nil {
		s.mu.Unlock()
		return nil
	}
	app := eng.appFamilies()
	system, listed, gen := s.families, s.listed, s.familiesGen
	var list func() []FontFamily
	if !listed {
		list = eng.systemFamilies()
	}
	s.mu.Unlock()
	if !listed {
		if list != nil {
			system = list()
		}
		s.mu.Lock()
		if s.familiesGen == gen {
			s.families, s.listed = system, true
		}
		s.mu.Unlock()
	}
	seen := map[string]int{} // the index of each family, by lowercased name
	var out []FontFamily
	add := func(families []FontFamily, registered bool) {
		from := len(out)
		for _, f := range families {
			key := strings.ToLower(f.Name)
			i, ok := seen[key]
			switch {
			case f.Name == "":
			case !ok:
				f.Registered = registered
				seen[key] = len(out)
				out = append(out, f)
			case i >= from:
				// Fonts of one family, as its bold after its regular: it is
				// monospaced if one of them is.
				out[i].Monospaced = out[i].Monospaced || f.Monospaced
			}
		}
		slices.SortFunc(out[from:], func(a, b FontFamily) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Name, b.Name))
		})
	}
	add(app, true)
	add(system, false)
	return out
}

// Preload starts the text engine and finds the system UI font, which the
// first layout otherwise waits for.
func (s *System) Preload() {
	if s == nil || s.closed.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	s.font(Style{})
}

// forgetAll lets go of the fonts and what refers to them.
func (s *System) forgetAll(f fontForgetter) {
	s.gen++
	s.clearLayouts()
	clear(s.marks)
	clear(s.fonts)
	if !s.sharedPool {
		s.pool.mu.Lock()
		clear(s.pool.glyphs)
		s.pool.blankGlyphs = 0
		clear(s.pool.places)
		clear(s.pool.runs)
		s.pool.mu.Unlock()
	}
	f.forgetFonts()
}

// Forget lets go of what the System can make again: layouts, fonts, glyphs,
// as the system runs short of memory.
func (s *System) Forget() {
	if s == nil {
		return
	}
	s.forgetWorkers()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	if f, ok := s.eng.(fontForgetter); ok {
		s.forgetAll(f)
		f.releaseFonts()
	}
}

// endFrame forgets evicted fonts, oversized cached layouts, and optional TTL
// entries after each frame. Shared atlasPool frame counters are stepped once by
// the pool owner via atlasPool.EndFrame.
func (s *System) endFrame() {
	if s == nil {
		return
	}
	if !s.endFrameMain() {
		return
	}
	s.endFrameWorkers()
}

func (s *System) endFrameMain() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return false
	}
	if !s.sharedPool {
		s.pool.EndFrame()
	}

	s.frame++
	if k, ok := s.eng.(shapingKeeper); ok {
		k.endFrame()
	}
	f, ok := s.eng.(fontForgetter)
	if ok {
		f.releaseFonts()
	}
	if ok && f.fontCount() > maxFonts {
		if trimmer, ok := s.eng.(fontTrimmer); ok {
			evicted := trimmer.trimFonts(3 * maxFonts / 4)
			if len(evicted) > 0 {
				gone := make(map[*Font]struct{}, len(evicted))
				for _, ef := range evicted {
					gone[ef] = struct{}{}
				}
				for k, sf := range s.fonts {
					if _, ok := gone[sf]; ok {
						delete(s.fonts, k)
					}
				}
				if s.pool != nil {
					s.pool.mu.Lock()
					s.pool.deleteFontEntriesLocked(evicted)
					s.pool.mu.Unlock()
				}
			}
		} else {
			s.forgetAll(f)
			return true
		}
	}
	for s.oldest != nil && s.overLayoutBudget(0) {
		s.removeLayout(s.oldest)
	}
	if s.layoutTTL > 0 {
		for s.oldest != nil && s.frame-s.oldest.used > s.layoutTTL {
			s.removeLayout(s.oldest)
		}
	}
	return true
}

// ReleaseShaping lets go of what the engine keeps of text shaped lately, and
// shrinks oversized transient shape atlases while keeping glyph atlases warm.
func (s *System) ReleaseShaping() {
	if s == nil {
		return
	}
	s.releaseWorkerShaping()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	if k, ok := s.eng.(shapingKeeper); ok {
		k.releaseShaping()
	}
	if s.pool != nil {
		s.pool.mu.Lock()
		s.pool.shrinkShapeAtlasLocked()
		s.pool.mu.Unlock()
	}
}

// TrimMemory releases shaping state, cached layouts/marks, transient placement
// entries, and shrinks unpinned cold glyph, shape, and color atlas pages under memory pressure.
func (s *System) TrimMemory() {
	if s == nil {
		return
	}
	s.releaseWorkerShaping()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return
	}
	if k, ok := s.eng.(shapingKeeper); ok {
		k.releaseShaping()
	}
	s.clearLayouts()
	if len(s.marks) > 0 {
		s.marks = map[markKey]float32{}
	}
	if s.pool != nil {
		s.pool.mu.Lock()
		if len(s.pool.places) > 0 {
			s.pool.places = map[placeKey]placement{}
		}
		s.pool.shrinkAtlasesLocked()
		s.pool.mu.Unlock()
	}
}
