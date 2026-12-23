package ui

import (
	"cmp"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/input"
)

type pendingScrollIntoReq struct {
	key  NodeKey
	ref  *Ref
	opts ScrollIntoOpts
}

// ScrollState is a zero-value embeddable scroll controller for GPU-bound Scroll
// containers. Embed directly as a struct field, allocate as `&ui.ScrollState{}`,
// or retain inline via `ui.Use[ui.ScrollState](c)`.
type ScrollState struct {
	mu                           sync.Mutex
	v                            *Root
	ch, normCh, progCh           [2]rt.ChannelID
	axes                         ScrollAxes
	offset, max                  [2]float32
	contentW, contentH           float32
	viewportW, viewportH         float32
	pendPos, pendDelta, pendAnim bool
	hasPend                      atomic.Bool
	pendP, pendD                 [2]float32
	pendSpec                     SpringSpec
}

func (s *ScrollState) ensureChannels(v *Root, withProgress bool) {
	if s == nil || v == nil || v.surf == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.v != nil && s.v != v {
		s.releaseLocked()
	}
	s.v = v
	for a := range 2 {
		if !s.ch[a].Valid() {
			s.ch[a] = v.surf.CreateChannel(rt.ChanScroll, s.offset[a])
		}
		if withProgress && s.ch[a].Valid() {
			if !s.normCh[a].Valid() {
				s.normCh[a] = v.surf.CreateChannel(rt.ChanExpr, 0)
			}
			if !s.progCh[a].Valid() {
				s.progCh[a] = v.surf.CreateChannel(rt.ChanExpr, 0)
			}
			inv := float32(0)
			if s.max[a] > 0 {
				inv = 1 / s.max[a]
			}
			v.surf.SetExpr(s.normCh[a], rt.ExprMul, s.ch[a], 0, 0, 0, inv)
			v.surf.SetExpr(s.progCh[a], rt.ExprClamp, 0, 0, s.normCh[a], 0, 1)
		}
	}
}

func (s *ScrollState) releaseLocked() {
	if s.v != nil {
		for _, arr := range [3][2]rt.ChannelID{s.ch, s.normCh, s.progCh} {
			for _, ch := range arr {
				if ch.Valid() {
					s.v.releaseChannelFull(ch)
				}
			}
		}
	}
	s.v, s.ch, s.normCh, s.progCh, s.max = nil, [2]rt.ChannelID{}, [2]rt.ChannelID{}, [2]rt.ChannelID{}, [2]float32{}
	s.pendPos, s.pendDelta, s.pendAnim = false, false, false
	s.pendP, s.pendD, s.pendSpec = [2]float32{}, [2]float32{}, SpringSpec{}
	s.hasPend.Store(false)
}

func (s *ScrollState) Dispose() {
	if s != nil {
		s.mu.Lock()
		s.releaseLocked()
		s.mu.Unlock()
	}
}

func (s *ScrollState) detach(v *Root) {
	if s != nil {
		s.mu.Lock()
		if s.v == v {
			s.releaseLocked()
		}
		s.mu.Unlock()
	}
}

func (s *ScrollState) axisFloat(c *Ctx, ax int, isProg bool) Channel {
	if s == nil {
		return Channel{}
	}
	var xy [2]float32
	xy[0], xy[1] = s.Offset()
	val, kind := xy[ax], floatExprScrollX+floatExprKind(ax*2)
	if isProg {
		s.mu.Lock()
		m := s.max[ax]
		s.mu.Unlock()
		val, kind = 0, floatExprScrollProgressX+floatExprKind(ax*2)
		if m > 0 {
			val = clamp01(xy[ax] / m)
		}
	}
	if c == nil || c.v == nil {
		return Channel{val: val}
	}
	s.ensureChannels(c.v, isProg)
	var ch rt.ChannelID
	s.mu.Lock()
	if isProg {
		ch = s.progCh[ax]
	} else {
		ch = s.ch[ax]
	}
	s.mu.Unlock()
	var hi float32
	if isProg {
		hi = 1
	}
	return Channel{
		val:    val,
		handle: c.allocFloatExpr(floatExpr{kind: kind, bounded: isProg, scroll: s, ch: ch, val: val, hi: hi}),
		ch:     ch,
	}
}

func (s *ScrollState) OffsetX(c *Ctx) Channel   { return s.axisFloat(c, 0, false) }
func (s *ScrollState) ProgressX(c *Ctx) Channel { return s.axisFloat(c, 0, true) }
func (s *ScrollState) OffsetY(c *Ctx) Channel   { return s.axisFloat(c, 1, false) }
func (s *ScrollState) ProgressY(c *Ctx) Channel { return s.axisFloat(c, 1, true) }

func (s *ScrollState) Offset() (x, y float32) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.offset
	if s.pendPos && (!s.pendAnim || s.pendSpec.Instant) {
		out = s.pendP
		if s.pendDelta {
			out[0] = max(out[0]+s.pendD[0], 0)
			out[1] = max(out[1]+s.pendD[1], 0)
		}
		return out[0], out[1]
	}
	if s.v != nil && s.v.surf != nil && !s.v.detached.Load() {
		bank := s.v.surf.ChannelBank()
		masks := [2]ScrollAxes{ScrollHorizontal, ScrollVertical}
		for a := range 2 {
			if s.axes != 0 && s.axes&masks[a] == 0 {
				continue
			}
			if !s.ch[a].Valid() {
				continue
			}
			if val, ok := bank.Value(s.ch[a]); ok {
				out[a] = val
				s.offset[a] = val
			}
		}
	}
	if s.pendDelta {
		out[0] = max(out[0]+s.pendD[0], 0)
		out[1] = max(out[1]+s.pendD[1], 0)
	}
	return out[0], out[1]
}
func (s *ScrollState) ContentSize() (float32, float32) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.contentW, s.contentH
}
func (s *ScrollState) ViewportSize() (float32, float32) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewportW, s.viewportH
}

func (s *ScrollState) move(x, y float32, delta, animate bool, spec SpringSpec, wake bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.v == nil || (!s.ch[0].Valid() && !s.ch[1].Valid()) || s.v.buildDepth.Load() > 0 {
		if delta {
			s.pendDelta, s.pendD[0], s.pendD[1] = true, s.pendD[0]+x, s.pendD[1]+y
		} else {
			s.pendPos, s.pendAnim, s.pendP, s.pendSpec = true, animate, [2]float32{max(x, 0), max(y, 0)}, spec
			s.pendDelta, s.pendD = false, [2]float32{}
		}
		s.hasPend.Store(true)
		if wake && s.v != nil {
			s.v.markLayoutDirty()
		}
		return
	}
	if delta {
		for a := range 2 {
			if val, ok := s.v.surf.ChannelBank().Value(s.ch[a]); s.ch[a].Valid() && ok {
				s.offset[a] = val
			}
		}
		x, y = s.offset[0]+x, s.offset[1]+y
	}
	cXY := [2]float32{min(max(x, 0), max(s.contentW-s.viewportW, 0)), min(max(y, 0), max(s.contentH-s.viewportH, 0))}
	masks := [2]ScrollAxes{ScrollHorizontal, ScrollVertical}
	for a := range 2 {
		if s.axes == 0 || s.axes&masks[a] != 0 {
			if !animate || spec.Instant {
				s.offset[a] = cXY[a]
			}
			if s.v.surf != nil && !s.v.detached.Load() && s.ch[a].Valid() {
				if animate {
					s.v.surf.AnimateChannel(s.ch[a], cXY[a], rt.AnimSpec{Kind: rt.ChanSpring, Spring: spec})
				} else {
					s.v.surf.SetChannel(s.ch[a], cXY[a])
				}
			}
		}
	}
	if wake && s.v != nil && s.v.hasDeferredScroll.Load() {
		s.v.markLayoutDirty()
	}
}
func (s *ScrollState) ScrollTo(x, y float32) { s.move(x, y, false, false, SpringSpec{}, true) }
func (s *ScrollState) AnimateTo(x, y float32, opts ...SpringSpec) {
	var sp SpringSpec
	if len(opts) > 0 {
		sp = opts[0]
	}
	s.move(x, y, false, true, sp, true)
}
func (s *ScrollState) ScrollBy(dx, dy float32) { s.move(dx, dy, true, false, SpringSpec{}, true) }
func (s *ScrollState) ApplyScroll(dx, dy float32, phase input.ScrollPhase, precise bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.v == nil || s.v.surf == nil || s.v.detached.Load() {
		return
	}
	ax := s.ch[0].Valid() && s.axes&ScrollHorizontal != 0 && s.v.surf.ApplyWheel(s.ch[0], dx, precise, phase)
	ay := s.ch[1].Valid() && s.axes&ScrollVertical != 0 && s.v.surf.ApplyWheel(s.ch[1], dy, precise, phase)
	if ax || ay {
		s.v.surf.RequestWake()
	}
}

func ensureScrollNodeChannelsOnly(v *Root, sn *scrollNodeState, axes ScrollAxes) {
	if v == nil || v.surf == nil || sn == nil {
		return
	}
	if st := sn.state; st != nil {
		st.ensureChannels(v, false)
		st.mu.Lock()
		st.axes = axes
		if axes&ScrollHorizontal != 0 {
			sn.chX = st.ch[0]
		} else {
			sn.chX = 0
		}
		if axes&ScrollVertical != 0 {
			sn.chY = st.ch[1]
		} else {
			sn.chY = 0
		}
		st.mu.Unlock()
	}
	if axes&ScrollHorizontal != 0 && !sn.chX.Valid() {
		sn.chX = v.surf.CreateChannel(rt.ChanScroll, 0)
	}
	if axes&ScrollVertical != 0 && !sn.chY.Valid() {
		sn.chY = v.surf.CreateChannel(rt.ChanScroll, 0)
	}
}

func ensureScrollChannels(v *Root, id NodeID, sn *scrollNodeState) (rt.ChannelID, rt.ChannelID) {
	if v == nil || v.surf == nil || sn == nil {
		return 0, 0
	}
	axes := cmp.Or(sn.opts.Axes, ScrollVertical)
	ensureScrollNodeChannelsOnly(v, sn, axes)
	if int(id) < v.nodeLen() {
		b := v.box(id)
		updateScrollBounds(v, id, max(b.ContentW, b.Rect[2]), max(b.ContentH, b.Rect[3]), b.Rect[2], b.Rect[3])
	}
	return sn.chX, sn.chY
}

func scrollSpecForAxis(maxOff, vp, snapInt float32, snapPts []float32, opts ScrollOpts) motion.ScrollSpec {
	stiff, damp, mass, sEps, vEps := opts.BounceStiffness, opts.BounceDamping, 0.0, 0.0, 0.0
	if opts.Spring.Stiffness > 0 {
		stiff, damp, mass, sEps, vEps = opts.Spring.Stiffness, opts.Spring.Damping, opts.Spring.Mass, opts.Spring.SettleEps, opts.Spring.VelocityEps
	}
	return motion.ScrollSpec{
		MaxOffset:        maxOff,
		ViewportSize:     vp,
		Friction:         opts.Friction,
		BounceStiffness:  stiff,
		BounceDamping:    damp,
		BounceMass:       mass,
		BounceSettleEps:  sEps,
		BounceVelEps:     vEps,
		OverscrollResist: opts.OverscrollResist,
		OverscrollLimit:  opts.OverscrollLimit,
		WheelOverscroll:  opts.WheelOverscroll,
		SnapInterval:     snapInt,
		SnapPoints:       snapPts,
	}
}

func updateScrollBounds(v *Root, id NodeID, contentW, contentH, vpW, vpH float32) {
	if v == nil || v.surf == nil || v.scrolls == nil || v.scrolls[id] == nil {
		return
	}
	sn := v.scrolls[id]
	axes := cmp.Or(sn.opts.Axes, ScrollVertical)
	maxXY, vpXY := [2]float32{max(contentW-vpW, 0), max(contentH-vpH, 0)}, [2]float32{vpW, vpH}
	snaps, pts := [2]float32{sn.opts.SnapIntervalX, sn.opts.SnapIntervalY}, [2][]float32{sn.opts.SnapPointsX, sn.opts.SnapPointsY}
	chs := [2]rt.ChannelID{sn.chX, sn.chY}
	for a := range 2 {
		if chs[a].Valid() {
			v.surf.ConfigureScroll(chs[a], scrollSpecForAxis(maxXY[a], vpXY[a], snaps[a], pts[a], sn.opts))
		}
	}
	st := sn.state
	if st == nil {
		return
	}
	st.mu.Lock()
	st.v, st.axes, st.max = v, axes, maxXY
	bank := v.surf.ChannelBank()
	for a := range 2 {
		if chs[a].Valid() {
			st.ch[a] = chs[a]
			if val, ok := bank.Value(chs[a]); ok {
				st.offset[a] = val
				continue
			}
		}
		if clamped := min(max(st.offset[a], 0), maxXY[a]); clamped != st.offset[a] {
			st.offset[a] = clamped
		}
	}
	st.contentW, st.contentH, st.viewportW, st.viewportH = contentW, contentH, vpW, vpH
	hasPos, hasAnim, p, pSpec, hasDlt, d := st.pendPos, st.pendAnim, st.pendP, st.pendSpec, st.pendDelta, st.pendD
	st.pendPos, st.pendAnim, st.pendDelta, st.pendD, st.pendSpec = false, false, false, [2]float32{}, SpringSpec{}
	st.hasPend.Store(false)
	hasProg := st.progCh[0].Valid() || st.progCh[1].Valid()
	st.mu.Unlock()
	if hasProg {
		st.ensureChannels(v, true)
	}
	if hasPos {
		if hasAnim {
			st.AnimateTo(p[0], p[1], pSpec)
		} else {
			st.ScrollTo(p[0], p[1])
		}
	}
	if hasDlt {
		st.ScrollBy(d[0], d[1])
	}
}

func (v *Root) nodeScrollOffset(id NodeID) (sx, sy float32) {
	if v != nil && v.surf != nil && v.scrolls != nil {
		if sn := v.scrolls[id]; sn != nil {
			bank := v.surf.ChannelBank()
			sx, _ = bank.Value(sn.chX)
			sy, _ = bank.Value(sn.chY)
		}
	}
	return sx, sy
}

const (
	scrollViewportIDMask         = uint64(1) << 63
	viewportPrefetchTriggerRatio = float32(0.25)
)

func scrollViewportID(id NodeID) uint64 { return scrollViewportIDMask | uint64(id) }

func decodeScrollViewportID(vpID uint64) (NodeID, bool) {
	if vpID&scrollViewportIDMask == 0 {
		return 0, false
	}
	return NodeID(vpID &^ scrollViewportIDMask), true
}

func scrollPrefetchTrigger(overscan float32) float32 {
	return overscan * viewportPrefetchTriggerRatio
}

func (v *Root) scrollViewportContentSize(sid NodeID, horizontal bool) float32 {
	if v == nil || sid == 0 || int(sid) >= v.nodeLen() {
		return 0
	}
	mainIdx, _ := axisIndices(horizontal)
	r := v.box(sid).Rect
	if r[2+mainIdx] <= 0 {
		return 0
	}
	ins := v.nodeContentInsets(sid, false)
	pad := [2]float32{ins.Left + ins.Right, ins.Top + ins.Bottom}
	return max(r[2+mainIdx]-pad[mainIdx], 1)
}

func (v *Root) syncForWindowScrolls() {
	if v == nil || !v.hasDeferredScroll.Load() || len(v.scrolls) == 0 {
		return
	}
	marked := false
	for sid, sn := range v.scrolls {
		if sn == nil || len(sn.forWindows) == 0 || !v.nodeAlive(sid) {
			continue
		}
		sx, sy := v.scrollOffsetForLayout(sid)
		for _, win := range sn.forWindows {
			if win == nil || win.scopeID == 0 {
				continue
			}
			scrollMain, _ := axisSplit(win.horizontal, sx, sy)
			vpMain := v.scrollViewportContentSize(sid, win.horizontal)
			if win.needsRefill(scrollMain, vpMain) {
				v.markScopeDirtyFlag(win.scopeID)
				marked = true
			}
		}
	}
	if marked {
		v.nonLeafEmitDirty = true
		v.needsBuild.Store(true)
	}
}

func (v *Root) onViewportNeed(need rt.ViewportNeed) {
	if v == nil || need.ViewportID == 0 {
		return
	}
	sid, ok := decodeScrollViewportID(need.ViewportID)
	if !ok || !v.nodeAlive(sid) {
		return
	}
	sn := v.scrolls[sid]
	if sn == nil {
		return
	}
	sn.vpScrollX, sn.vpScrollY, sn.hasVPScroll = need.OffsetX, need.OffsetY, true
	if len(sn.forWindows) > 0 {
		markedWin := false
		for _, win := range sn.forWindows {
			if win == nil || win.scopeID == 0 {
				continue
			}
			scrollMain, _ := axisSplit(win.horizontal, need.OffsetX, need.OffsetY)
			vpMain := v.scrollViewportContentSize(sid, win.horizontal)
			if vpMain <= 0 {
				vpMain, _ = axisSplit(win.horizontal, need.ViewportW, need.ViewportH)
			}
			if win.needsRefill(scrollMain, vpMain) {
				v.markScopeDirtyFlag(win.scopeID)
				markedWin = true
			}
		}
		if markedWin {
			v.nonLeafEmitDirty = true
			v.markBuildDirty()
			return
		}
	}
	if sn.hasDeferred {
		if len(sn.forWindows) == 0 || v.scrollOverscanDirty(sid, sn) {
			v.markNodeDirty(sid, nodeDirtyLayout)
			v.markLayoutDirty()
		}
		return
	}
	if sn.hasClipSkipped {
		if len(sn.forWindows) == 0 ||
			axisOverscanDirty(need.OffsetX, sn.lastEmitScrollX, sn.lastOverscanX) ||
			axisOverscanDirty(need.OffsetY, sn.lastEmitScrollY, sn.lastOverscan) {
			v.nonLeafEmitDirty = true
			v.markEmitDirty()
		}
	}
}

func (v *Root) execScrollIntoViewID(tid NodeID, opts ScrollIntoOpts) {
	if v == nil || v.surf == nil || !v.nodeAlive(tid) {
		return
	}
	v.realizeDeferredAncestors(tid)
	tb := v.box(tid)
	r0 := [2]float32{-opts.Margin.Left, -opts.Margin.Top}
	r1 := [2]float32{tb.Rect[2] + opts.Margin.Right, tb.Rect[3] + opts.Margin.Bottom}
	for cur := tid; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		cb := v.box(cur)
		for a := range 2 {
			r0[a], r1[a] = r0[a]+cb.Rect[a], r1[a]+cb.Rect[a]
		}
		if v.hdr(cur).Flags&nodeFlagPortal != 0 {
			break
		}
		if p := v.hdr(cur).Parent; p != 0 && int(p) < v.nodeLen() && v.sty(p).HasScroll && v.scrolls[p] != nil {
			sn := v.scrolls[p]
			sx, sy := v.scrollOffsetForLayout(p)
			pb := v.box(p)
			offs, vp, cw := [2]float32{sx, sy}, [2]float32{pb.Rect[2], pb.Rect[3]}, [2]float32{max(pb.ContentW, pb.Rect[2]), max(pb.ContentH, pb.Rect[3])}
			var chs [2]rt.ChannelID
			needScroll := (vp[0] > 0 && (r0[0] < offs[0] || r1[0] > offs[0]+vp[0])) || (vp[1] > 0 && (r0[1] < offs[1] || r1[1] > offs[1]+vp[1]))
			if needScroll {
				chs[0], chs[1] = ensureScrollChannels(v, p, sn)
			}
			scrolled := false
			for a := range 2 {
				if chs[a].Valid() && vp[a] > 0 {
					nxt := offs[a]
					if r0[a] < offs[a] {
						nxt = r0[a]
					} else if r1[a] > offs[a]+vp[a] {
						nxt = r1[a] - vp[a]
					}
					if nxt = min(max(nxt, 0), max(cw[a]-vp[a], 0)); nxt != offs[a] {
						if opts.Animate {
							sp := opts.Spring
							if sp.Stiffness <= 0 && !sp.Instant {
								sp = sn.opts.Spring
							}
							v.surf.AnimateChannel(chs[a], nxt, rt.AnimSpec{Kind: rt.ChanSpring, Spring: sp})
						} else {
							v.surf.SetChannel(chs[a], nxt)
							if sn.state != nil {
								sn.state.mu.Lock()
								sn.state.offset[a] = nxt
								sn.state.mu.Unlock()
							}
						}
						offs[a] = nxt
						scrolled = true
					}
				}
				r0[a], r1[a] = r0[a]-offs[a], r1[a]-offs[a]
			}
			if scrolled && (sn.hasDeferred || len(sn.forWindows) > 0 || v.hasDeferredScroll.Load()) {
				v.markNodeDirty(p, nodeDirtyLayout)
				v.nonScopeLayoutDirty = true
				v.markLayoutDirty()
			}
		}
	}
}
