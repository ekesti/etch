package pane

import (
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ScrollbarOrientation identifies the axis of a ScrollArea scrollbar.
type ScrollbarOrientation uint8

const (
	ScrollVertical ScrollbarOrientation = iota
	ScrollHorizontal
)

// ScrollbarParts exposes the headless track and thumb handles alongside live
// geometry and interaction state to custom ScrollArea scrollbar renderers.
type ScrollbarParts struct {
	Orientation ScrollbarOrientation
	Track       ui.Node
	Thumb       ui.Node
	Progress    ui.Channel
	Opacity     ui.Channel
	ThumbSize   float32
	ThumbOffset float32
	MaxOffset   float32
	Visible     bool
	Dragging    bool
	Hovered     bool
	Active      bool
}

// ScrollbarStyle configures built-in overlay scrollbar styling, hover-fading,
// and optional gutter reservation. The built-in styled renderer is used for an
// axis only when Enabled is set and the matching RenderVBar/RenderHBar is nil;
// AutoHide, IdleDelay, FadeDuration, ReserveGutter, and EndInset also apply to
// custom renderers.
type ScrollbarStyle struct {
	// Enabled opts into the built-in styled scrollbar renderer.
	Enabled        bool
	ThumbColor     ui.Color
	HoverColor     ui.Color
	TrackColor     ui.Color
	Thickness      float32
	HoverThickness float32
	Inset          float32
	EndInset       float32
	Radius         float32
	AutoHide       bool
	IdleDelay      time.Duration
	FadeDuration   time.Duration
	ReserveGutter  bool
}

// ScrollAreaOpts configures a headless ScrollArea viewport and optional custom scrollbars.
type ScrollAreaOpts struct {
	Axes          ui.ScrollAxes
	Dir           ui.Dir
	MinThumbSize  float32
	ScrollbarSize float32
	ScrollOpts    ui.ScrollOpts
	Scrollbar     ScrollbarStyle
	Label         string
	Description   string
	TestID        string
	RenderVBar    func(c *ui.Ctx, bar ScrollbarParts)
	RenderHBar    func(c *ui.Ctx, bar ScrollbarParts)
}

type scrollAxisState struct {
	dragState    ui.State[bool]
	hover        ui.State[bool]
	active       ui.State[bool]
	lastWakeAt   time.Duration
	hasWake      bool
	trackLen     ui.State[float32]
	trackLenVal  float32
	trackForVP   float32
	trackForGap  float32
	dragging     bool
	dragStartPos float32
	dragStartOff float32
	trackHovered bool
	thumbHovered bool
}

func (ax *scrollAxisState) wakeOnScroll(now time.Duration, autoHide bool) {
	if ax == nil {
		return
	}
	ax.lastWakeAt = now
	ax.hasWake = true
	if !autoHide {
		return
	}
	if !ax.active.Peek() {
		ax.active.Set(true)
	}
}

type scrollAreaState struct {
	fallbackScroll ui.ScrollState
	layoutTick     ui.State[int]
	vpW, vpH       float32
	cw, ch         float32
	lastOffX       float32
	lastOffY       float32
	offInit        bool
	vAxis, hAxis   scrollAxisState
}

// ScrollArea builds a clipped GPU-scrollable viewport overlaid with headless
// vertical and/or horizontal scrollbar tracks and draggable thumbs driven
// directly by ui.ScrollState / rt.ChannelBank progress expressions.
func ScrollArea(
	c *ui.Ctx,
	scroll *ui.ScrollState,
	renderContent func(c *ui.Ctx),
	opts ...ScrollAreaOpts,
) ui.Node {
	root := ui.ZStack(c)
	if c == nil {
		return root
	}

	var o ScrollAreaOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	isRTL := c.EffectiveDir() == ui.DirRTL
	if o.Dir != ui.DirAuto {
		root = root.Dir(o.Dir)
		isRTL = o.Dir == ui.DirRTL
	}
	axes := o.Axes
	if axes == ui.ScrollNone {
		axes = o.ScrollOpts.Axes
	}
	if axes == ui.ScrollNone {
		axes = ui.ScrollVertical
	}
	minThumbSize := o.MinThumbSize
	if minThumbSize <= 0 {
		minThumbSize = 24
	}
	barSize := o.ScrollbarSize
	if barSize <= 0 {
		maxThick := max(o.Scrollbar.Thickness, o.Scrollbar.HoverThickness)
		if maxThick > 0 {
			inset := o.Scrollbar.Inset
			if inset <= 0 {
				inset = 2
			}
			barSize = max(maxThick+inset*2, 10)
		} else {
			barSize = 8
		}
	}
	renderV := o.RenderVBar
	renderH := o.RenderHBar
	if o.Scrollbar.Enabled {
		defRender := defaultScrollbarRenderer(o.Scrollbar, isRTL, c.Env().Dark)
		if renderV == nil && axes&ui.ScrollVertical != 0 {
			renderV = defRender
		}
		if renderH == nil && axes&ui.ScrollHorizontal != 0 {
			renderH = defRender
		}
	}
	idleDelay := o.Scrollbar.IdleDelay
	if idleDelay <= 0 {
		idleDelay = 800 * time.Millisecond
	}
	fadeDur := o.Scrollbar.FadeDuration
	if fadeDur <= 0 {
		fadeDur = 200 * time.Millisecond
	}

	root.Body(func() {
		st := ui.Use[scrollAreaState](c)

		sc := scroll
		if sc == nil {
			sc = o.ScrollOpts.State
		}
		if sc == nil {
			sc = &st.fallbackScroll
		}
		if !st.offInit {
			st.lastOffX, st.lastOffY = sc.Offset()
			st.offInit = true
		}

		syncBounds := func(vw, vh, cw, ch float32) {
			if vw != st.vpW || vh != st.vpH || cw != st.cw || ch != st.ch {
				st.vpW, st.vpH = vw, vh
				st.cw, st.ch = cw, ch
				st.layoutTick.Set(st.layoutTick.Peek() + 1)
			}
		}

		scrollOpts := o.ScrollOpts
		scrollOpts.State = sc
		scrollOpts.Axes = axes
		userOnOffset := o.ScrollOpts.OnOffset
		scrollOpts.OnOffset = func(x, y float32) {
			now := c.Now()
			if x != st.lastOffX {
				st.lastOffX = x
				st.hAxis.wakeOnScroll(now, o.Scrollbar.AutoHide)
			}
			if y != st.lastOffY {
				st.lastOffY = y
				st.vAxis.wakeOnScroll(now, o.Scrollbar.AutoHide)
			}
			if userOnOffset != nil {
				userOnOffset(x, y)
			}
		}

		viewport := ui.Box(c).
			Fill().
			Clip(ui.ClipRect).
			Scroll(scrollOpts).
			Access(ui.Access{
				Role:        input.RoleScroll,
				Label:       o.Label,
				Description: o.Description,
				TestID:      o.TestID,
			}).
			OnLayout(func(bounds, _ geom.RectF) {
				cw, ch := sc.ContentSize()
				if cw <= 0 {
					cw = st.cw
				}
				if ch <= 0 {
					ch = st.ch
				}
				syncBounds(float32(bounds.W), float32(bounds.H), cw, ch)
			})

		viewport.Body(func() {
			if renderContent == nil {
				return
			}
			cwBox := ui.Box(c)
			if axes&ui.ScrollHorizontal == 0 {
				cwBox = cwBox.W(ui.Fill)
			}
			if axes&ui.ScrollVertical == 0 {
				cwBox = cwBox.H(ui.Fill)
			}
			if o.Scrollbar.ReserveGutter {
				var gPad ui.Edge
				if renderV != nil && axes&ui.ScrollVertical != 0 {
					if isRTL {
						gPad.Left = barSize
					} else {
						gPad.Right = barSize
					}
				}
				if renderH != nil && axes&ui.ScrollHorizontal != 0 {
					gPad.Bottom = barSize
				}
				cwBox = cwBox.Pad(gPad)
			}
			cwBox.OnLayout(func(bounds, _ geom.RectF) {
				vw, vh := sc.ViewportSize()
				if vw <= 0 {
					vw = st.vpW
				}
				if vh <= 0 {
					vh = st.vpH
				}
				syncBounds(vw, vh, float32(bounds.W), float32(bounds.H))
			}).Body(func() {
				renderContent(c)
			})
		})

		if renderV == nil && renderH == nil {
			return
		}

		ui.Scope(c, func(c *ui.Ctx) {
			_ = st.layoutTick.Get(c)
			vDragging := st.vAxis.dragState.Get(c)
			hDragging := st.hAxis.dragState.Get(c)
			vHovered := st.vAxis.hover.Get(c)
			hHovered := st.hAxis.hover.Get(c)
			vActive := st.vAxis.active.Get(c)
			hActive := st.hAxis.active.Get(c)
			measuredVTrack := st.vAxis.trackLen.Get(c)
			measuredHTrack := st.hAxis.trackLen.Get(c)

			vpW, vpH := sc.ViewportSize()
			if vpW <= 0 {
				vpW = st.vpW
			}
			if vpH <= 0 {
				vpH = st.vpH
			}
			cw, ch := sc.ContentSize()
			if cw <= 0 {
				cw = st.cw
			}
			if ch <= 0 {
				ch = st.ch
			}

			maxX := max(cw-vpW, 0)
			maxY := max(ch-vpH, 0)
			vVisible := renderV != nil && axes&ui.ScrollVertical != 0 && vpH > 0 && ch > vpH+0.01
			hVisible := renderH != nil && axes&ui.ScrollHorizontal != 0 && vpW > 0 && cw > vpW+0.01

			if !vVisible && st.vAxis.dragging {
				st.vAxis.dragging = false
				vDragging = false
				st.vAxis.dragState.Set(false)
			}
			if !hVisible && st.hAxis.dragging {
				st.hAxis.dragging = false
				hDragging = false
				st.hAxis.dragState.Set(false)
			}

			bottomGap := float32(0)
			if hVisible {
				bottomGap = barSize
			}
			rightGap := float32(0)
			if vVisible {
				rightGap = barSize
			}

			curX, curY := sc.Offset()

			ui.Box(c).Absolute().InsetTop(0).InsetRight(0).InsetBottom(0).InsetLeft(0).PassThrough().Clip(ui.ClipRect).Body(func() {
				if renderV != nil {
					ui.Key(c, "vbar", func() {
						buildScrollbar(c, scrollbarConfig{
							orient:        ScrollVertical,
							sc:            sc,
							ax:            &st.vAxis,
							isRTL:         isRTL,
							vpExtent:      vpH,
							contentExtent: ch,
							curOffset:     curY,
							maxOffset:     maxY,
							otherGap:      bottomGap,
							barSize:       barSize,
							minThumbSize:  minThumbSize,
							endInset:      o.Scrollbar.EndInset,
							autoHide:      o.Scrollbar.AutoHide,
							idleDelay:     idleDelay,
							fadeDur:       fadeDur,
							measuredTrack: measuredVTrack,
							visible:       vVisible,
							dragging:      vDragging,
							hovered:       vHovered,
							active:        vActive,
							render:        renderV,
						})
					})
				}
				if renderH != nil {
					ui.Key(c, "hbar", func() {
						buildScrollbar(c, scrollbarConfig{
							orient:        ScrollHorizontal,
							sc:            sc,
							ax:            &st.hAxis,
							isRTL:         isRTL,
							vpExtent:      vpW,
							contentExtent: cw,
							curOffset:     curX,
							maxOffset:     maxX,
							otherGap:      rightGap,
							barSize:       barSize,
							minThumbSize:  minThumbSize,
							endInset:      o.Scrollbar.EndInset,
							autoHide:      o.Scrollbar.AutoHide,
							idleDelay:     idleDelay,
							fadeDur:       fadeDur,
							measuredTrack: measuredHTrack,
							visible:       hVisible,
							dragging:      hDragging,
							hovered:       hHovered,
							active:        hActive,
							render:        renderH,
						})
					})
				}
			})
		})
	})

	return root
}

func defaultScrollbarRenderer(style ScrollbarStyle, isRTL, dark bool) func(c *ui.Ctx, bar ScrollbarParts) {
	thumbCol := style.ThumbColor
	if thumbCol == (ui.Color{}) {
		if dark {
			thumbCol = ui.RGBA(1, 1, 1, 0.28)
		} else {
			thumbCol = ui.RGBA(0, 0, 0, 0.26)
		}
	}
	hoverCol := style.HoverColor
	if hoverCol == (ui.Color{}) {
		if dark {
			hoverCol = ui.RGBA(1, 1, 1, 0.50)
		} else {
			hoverCol = ui.RGBA(0, 0, 0, 0.48)
		}
	}
	baseThick := style.Thickness
	if baseThick <= 0 {
		baseThick = 6
	}
	hoverThick := style.HoverThickness
	if hoverThick <= 0 {
		hoverThick = baseThick
	}
	inset := style.Inset
	if inset < 0 {
		inset = 0
	} else if inset == 0 && style.Thickness == 0 {
		inset = 2
	}

	return func(c *ui.Ctx, bar ScrollbarParts) {
		if style.TrackColor != (ui.Color{}) && bar.Visible {
			bar.Track.Bg(style.TrackColor)
		}
		if !bar.Visible {
			return
		}
		col := thumbCol
		thick := baseThick
		if bar.Hovered || bar.Dragging {
			col = hoverCol
			thick = hoverThick
		}
		rad := style.Radius
		if rad <= 0 {
			rad = thick * 0.5
		}
		isVert := bar.Orientation == ScrollVertical
		bar.Thumb.Draw(func(cv *ui.Canvas, rect geom.RectF) {
			var r geom.RectF
			if isVert {
				w := min(float64(thick), max(rect.W-float64(inset), 1))
				x := rect.X + rect.W - float64(inset) - w
				if isRTL {
					x = rect.X + float64(inset)
				}
				r = geom.RectF{X: x, Y: rect.Y, W: w, H: rect.H}
			} else {
				h := min(float64(thick), max(rect.H-float64(inset), 1))
				y := rect.Y + rect.H - float64(inset) - h
				r = geom.RectF{X: rect.X, Y: y, W: rect.W, H: h}
			}
			cv.FillRoundedRect(r, [4]float32{rad, rad, rad, rad}, col)
		})
	}
}

type scrollbarConfig struct {
	orient        ScrollbarOrientation
	sc            *ui.ScrollState
	ax            *scrollAxisState
	isRTL         bool
	vpExtent      float32
	contentExtent float32
	curOffset     float32
	maxOffset     float32
	otherGap      float32
	barSize       float32
	minThumbSize  float32
	endInset      float32
	autoHide      bool
	idleDelay     time.Duration
	fadeDur       time.Duration
	measuredTrack float32
	visible       bool
	dragging      bool
	hovered       bool
	active        bool
	render        func(c *ui.Ctx, bar ScrollbarParts)
}

func buildScrollbar(c *ui.Ctx, cfg scrollbarConfig) {
	isVert := cfg.orient == ScrollVertical
	endInset := max(cfg.endInset, 0)
	trackLen := max(cfg.vpExtent-cfg.otherGap-endInset*2, 0)
	if cfg.measuredTrack > 0 && cfg.ax.trackForVP == cfg.vpExtent && cfg.ax.trackForGap == cfg.otherGap {
		trackLen = cfg.measuredTrack
	}

	var thumbSize, travel, thumbOffset float32
	if cfg.visible && trackLen > 0 && cfg.contentExtent > 0 {
		minT := min(cfg.minThumbSize, trackLen)
		thumbSize = clampRange(trackLen*(cfg.vpExtent/cfg.contentExtent), minT, trackLen)
		travel = max(trackLen-thumbSize, 0)
		if cfg.maxOffset > 0 {
			thumbOffset = clamp01(cfg.curOffset/cfg.maxOffset) * travel
		}
	}

	var prog ui.Channel
	if isVert {
		prog = cfg.sc.ProgressY(c)
	} else {
		prog = cfg.sc.ProgressX(c)
	}

	active := cfg.active
	if cfg.autoHide && cfg.visible && active && !cfg.hovered && !cfg.dragging {
		now := c.Now()
		if !cfg.ax.hasWake {
			cfg.ax.lastWakeAt = now
			cfg.ax.hasWake = true
		}
		deadline := cfg.ax.lastWakeAt + cfg.idleDelay
		if now >= deadline {
			active = false
			cfg.ax.active.Set(false)
		} else {
			c.WakeAfter(deadline - now)
		}
	}
	stayVisible := !cfg.autoHide || active || cfg.hovered || cfg.dragging
	targetAlpha := float32(0)
	if stayVisible {
		targetAlpha = 1
	}
	opacity := ui.Channel{}
	if cfg.autoHide {
		opacity = ui.Transition(c, targetAlpha, ui.TransitionSpec{
			Duration: cfg.fadeDur,
			Instant:  c.Env().Preferences.ReduceMotion,
		})
	}

	track := ui.Box(c).
		Absolute().
		PreserveFocus().
		Cursor(input.CursorDefault)
	if cfg.autoHide {
		track.Bind().Opacity(opacity)
	}
	if isVert {
		track = track.
			InsetTop(endInset).
			InsetBottom(cfg.otherGap + endInset).
			W(ui.Px(cfg.barSize))
		if cfg.isRTL {
			track = track.InsetLeft(0)
		} else {
			track = track.InsetRight(0)
		}
	} else {
		track = track.
			InsetBottom(endInset).
			H(ui.Px(cfg.barSize))
		if cfg.isRTL {
			track = track.InsetLeft(cfg.otherGap + endInset).InsetRight(endInset)
		} else {
			track = track.InsetLeft(endInset).InsetRight(cfg.otherGap + endInset)
		}
	}

	scrollToAxis := func(target float32) {
		cx, cy := cfg.sc.Offset()
		if isVert {
			cfg.sc.ScrollTo(cx, target)
		} else {
			cfg.sc.ScrollTo(target, cy)
		}
	}

	pointerPos := func(ev *ui.InputEvent) float32 {
		if isVert {
			return ev.WindowY
		}
		return ev.WindowX
	}

	localPos := func(ev *ui.InputEvent) float32 {
		if isVert {
			return ev.LocalY
		}
		return ev.LocalX
	}

	if !cfg.visible {
		track = track.Collapsed()
	} else {
		track = track.
			OnLayout(func(bounds, _ geom.RectF) {
				tl := float32(bounds.W)
				if isVert {
					tl = float32(bounds.H)
				}
				if tl != cfg.ax.trackLenVal || cfg.ax.trackForVP != cfg.vpExtent || cfg.ax.trackForGap != cfg.otherGap {
					cfg.ax.trackLenVal = tl
					cfg.ax.trackForVP = cfg.vpExtent
					cfg.ax.trackForGap = cfg.otherGap
					cfg.ax.trackLen.Set(tl)
				}
			}).
			Input(ui.Input{
				Opaque:        true,
				PreserveFocus: true,
				OnPointerHover: func(entered bool, _ *ui.InputEvent) {
					cfg.ax.trackHovered = entered
					hovered := cfg.ax.trackHovered || cfg.ax.thumbHovered
					cfg.ax.hover.Set(hovered)
					if hovered {
						cfg.ax.wakeOnScroll(c.Now(), cfg.autoHide)
					} else {
						cfg.ax.lastWakeAt = c.Now()
						cfg.ax.hasWake = true
					}
				},
				OnPointerDown: func(ev *ui.InputEvent) {
					if ev.Button != 0 || !cfg.visible || travel <= 0 || cfg.maxOffset <= 0 {
						return
					}
					cfg.ax.wakeOnScroll(c.Now(), cfg.autoHide)
					targetPos := clampRange(localPos(ev)-thumbSize*0.5, 0, travel)
					scrollToAxis((targetPos / travel) * cfg.maxOffset)
					ev.StopPropagation()
				},
			})
	}

	var thumb ui.Node
	track.Body(func() {
		// The custom renderer runs inside Track's body (on every exit path, including the
		// collapsed-thumb one) so Track.Body(...) from the renderer composes with the thumb
		// instead of replacing it, and extra children append after it.
		defer func() {
			cfg.render(c, ScrollbarParts{
				Orientation: cfg.orient,
				Track:       track,
				Thumb:       thumb,
				Progress:    prog,
				Opacity:     opacity,
				ThumbSize:   thumbSize,
				ThumbOffset: thumbOffset,
				MaxOffset:   cfg.maxOffset,
				Visible:     cfg.visible,
				Dragging:    cfg.dragging,
				Hovered:     cfg.hovered,
				Active:      stayVisible,
			})
		}()
		thumb = ui.Box(c).
			Pos(0, 0).
			PreserveFocus().
			Cursor(input.CursorDefault)
		if !cfg.visible {
			thumb = thumb.Collapsed()
			return
		}
		if isVert {
			thumb = thumb.Size(ui.Fill, ui.Px(thumbSize))
			thumb.Bind().TranslateY(prog.Mul(c, travel))
		} else {
			thumb = thumb.Size(ui.Px(thumbSize), ui.Fill)
			thumb.Bind().TranslateX(prog.Mul(c, travel))
		}

		endDrag := func(ev *ui.InputEvent) {
			if !cfg.ax.dragging {
				return
			}
			cfg.ax.dragging = false
			cfg.ax.lastWakeAt = c.Now()
			cfg.ax.hasWake = true
			cfg.ax.dragState.Set(false)
			ev.ReleaseCapture()
			ev.StopPropagation()
		}

		thumb = thumb.Input(ui.Input{
			Opaque:        true,
			PreserveFocus: true,
			OnPointerHover: func(entered bool, _ *ui.InputEvent) {
				cfg.ax.thumbHovered = entered
				hovered := cfg.ax.trackHovered || cfg.ax.thumbHovered
				cfg.ax.hover.Set(hovered)
				if hovered {
					cfg.ax.wakeOnScroll(c.Now(), cfg.autoHide)
				} else {
					cfg.ax.lastWakeAt = c.Now()
					cfg.ax.hasWake = true
				}
			},
			OnPointerDown: func(ev *ui.InputEvent) {
				if ev.Button != 0 || !cfg.visible {
					return
				}
				ev.SetCapture()
				cfg.ax.dragging = true
				cfg.ax.dragState.Set(true)
				cfg.ax.wakeOnScroll(c.Now(), cfg.autoHide)
				cfg.ax.dragStartPos = pointerPos(ev)
				sx, sy := cfg.sc.Offset()
				if isVert {
					cfg.ax.dragStartOff = sy
				} else {
					cfg.ax.dragStartOff = sx
				}
				ev.StopPropagation()
			},
			OnPointerMove: func(ev *ui.InputEvent) {
				if !cfg.ax.dragging || travel <= 0 || cfg.maxOffset <= 0 {
					return
				}
				deltaPx := pointerPos(ev) - cfg.ax.dragStartPos
				target := clampRange(cfg.ax.dragStartOff+deltaPx*(cfg.maxOffset/travel), 0, cfg.maxOffset)
				scrollToAxis(target)
				ev.StopPropagation()
			},
			OnPointerUp:     endDrag,
			OnPointerCancel: endDrag,
		})
	})
}
