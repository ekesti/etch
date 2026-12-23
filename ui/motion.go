package ui

import (
	"math"
	"slices"
	"unsafe"

	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/motion"
)

type Channel struct {
	val    float32
	handle uint32
	ch     rt.ChannelID
}

var _ = [1]struct{}{}[unsafe.Sizeof(Channel{})-12]

func ConstChannel(v float32) Channel { return Channel{val: v} }
func (f Channel) Value() float32     { return f.val }

// Observe reads the live scalar value of f and subscribes the enclosing ui.Scope
// to rebuild whenever f changes (L1 -> L2 bridge), mirroring State.Get alongside
// Channel.Value().
//
// Prefer L1 channels (Spring, Transition, Tween, Lerp, Mix) with Node.Bind(),
// Node.Animate, Node.Interactive, or Shader uniforms for visuals (zero L2 rebuilds
// at 120-144 Hz). Confine Observe(c) to a tiny leaf ui.Scope only when Go-side
// layout reflow, formatted text, or procedural Canvas.Draw must react to a channel.
//
// Safe across scope and ui.Memo boundaries: Observe resolves f's persistent L1
// ChannelID directly from ChannelBank even when the parent scope did not rebuild,
// wakes only on actual value change or settle, and incurs zero VSync wakeups when
// the channel is settled or idle (including ScrollState channels).
func (f Channel) Observe(c *Ctx) float32 {
	if c == nil || c.v == nil || c.v.surf == nil || (f.ch == 0 && f.handle == 0) {
		return f.val
	}
	ch, liveVal, ok := c.v.resolveLiveChannel(f, c)
	if !ok || !ch.Valid() {
		return liveVal
	}
	if c.curScope != 0 {
		active := c.v.surf.ChannelBank().IsActive(ch)
		c.v.registerDrivenChan(ch, c.curScope, liveVal, active)
	}
	return liveVal
}

// Active reports whether f is backed by an actively animating L1 channel.
func (f Channel) Active(c *Ctx) bool {
	if (f.ch == 0 && f.handle == 0) || c == nil || c.v == nil || c.v.surf == nil {
		return false
	}
	ch, _, ok := c.v.resolveLiveChannel(f, c)
	return ok && c.v.surf.ChannelBank().IsActive(ch)
}

type floatExprKind uint8

const (
	floatExprConst floatExprKind = iota
	floatExprChannel
	floatExprExpr
	floatExprScrollX
	floatExprScrollProgressX
	floatExprScrollY
	floatExprScrollProgressY
)

type floatExpr struct {
	kind             floatExprKind
	bounded          bool
	hasTarget        bool
	ch               rt.ChannelID
	scroll           *ScrollState
	exprOp           rt.ExprOp
	argA, argB, argT uint32
	valA, valB, val  float32
	target           float32
	lo, hi           float32
}

func (c *Ctx) acquireMotionSlot(kind rt.ChannelKind, initial float32) (*motionSlot, bool) {
	if c == nil || c.v == nil || c.curScope == 0 || int(c.curScope) >= len(c.v.scopes) {
		return nil, false
	}
	v, ss := c.v, &c.v.scopes[c.curScope]
	nk := derivePathSlotKey(uint64(c.curScope), 0x02, uint32(ss.motionCursor+1), false)
	if n := len(c.buildFrames); n > 0 {
		fr := &c.buildFrames[n-1]
		fr.motionOrd++
		nk = derivePathSlotKey(fr.pathHash, 0x02, fr.motionOrd, fr.keyDepth > 0)
	}
	idx := -1
	if cur := ss.motionCursor; cur < len(ss.motions) && ss.motions[cur].key == nk && !ss.motions[cur].used {
		idx = cur
	} else if m, ok := ss.motionIndex[nk]; ok && m < len(ss.motions) && ss.motions[m].key == nk && !ss.motions[m].used {
		idx = m
	} else {
		for i := range ss.motions {
			if ss.motions[i].key == nk && !ss.motions[i].used {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		for dupOrd := uint32(1); slices.IndexFunc(ss.motions, func(m motionSlot) bool { return m.key == nk && m.used }) >= 0; dupOrd++ {
			nk = derivePathSlotKey(uint64(nk), 0x03, dupOrd, true)
			if j := slices.IndexFunc(ss.motions, func(m motionSlot) bool { return m.key == nk && !m.used }); j >= 0 {
				idx = j
				break
			}
		}
	}
	isNew := idx < 0
	if isNew {
		idx = len(ss.motions)
		ss.motions = append(ss.motions, motionSlot{key: nk, kind: kind, curVal: initial})
		if ss.motionIndex != nil {
			ss.motionIndex[nk] = idx
		} else if len(ss.motions) > 8 {
			ss.motionIndex = make(map[NodeKey]int, len(ss.motions))
			for i := range ss.motions {
				ss.motionIndex[ss.motions[i].key] = i
			}
		}
	}
	ss.motionCursor = idx + 1
	sl := &ss.motions[idx]
	sl.used = true
	if sl.ch.Valid() && sl.kind != kind {
		v.releaseChannelFull(sl.ch)
		*sl = motionSlot{key: sl.key, kind: kind, curVal: initial, used: true}
		if v.surf != nil {
			sl.ch = v.surf.CreateChannel(kind, initial)
		}
		isNew = true
	} else if !sl.ch.Valid() {
		if v.surf != nil {
			sl.ch = v.surf.CreateChannel(kind, initial)
		}
		sl.kind, sl.curVal, isNew = kind, initial, true
	} else if v.surf != nil {
		if val, ok := v.surf.ChannelBank().Value(sl.ch); ok {
			sl.curVal = val
		}
	}
	return sl, isNew
}

func transitionSpecChanged(a, b TransitionSpec) bool {
	return a.Duration != b.Duration ||
		a.Delay != b.Delay ||
		a.Bezier != b.Bezier ||
		a.Instant != b.Instant ||
		a.NoProportionalReverse != b.NoProportionalReverse ||
		(a.Curve == nil) != (b.Curve == nil)
}

func animChannelBounds(spec rt.AnimSpec, lo, hi float32, oneSidedUp, oneSidedDown bool) (float32, float32, bool) {
	bounded := true
	switch spec.Kind {
	case rt.ChanSpring:
		if spec.Spring.Instant {
			return lo, hi, true
		}
		k := spec.Spring.Stiffness
		d := spec.Spring.Damping
		m := spec.Spring.Mass
		if k <= 0 {
			k = 300
			if d <= 0 {
				d = 34
			}
		}
		if m <= 0.001 {
			m = 1
		}
		if d <= 0 || spec.Spring.InitialVelocity != 0 {
			bounded = false
		} else if crit := 2 * math.Sqrt(k*m); d < crit {
			zeta := d / crit
			overshoot := math.Exp(-math.Pi*zeta/math.Sqrt(1-zeta*zeta)) + 0.01
			pad := float32(overshoot) * (hi - lo)
			if !oneSidedUp {
				lo -= pad
			}
			if !oneSidedDown {
				hi += pad
			}
		}
	case rt.ChanTransition:
		if spec.Transition.Instant {
			return lo, hi, true
		}
		if spec.Transition.Curve != nil {
			bounded = false
		} else if bz := spec.Transition.Bezier; bz != ([4]float32{}) && (bz[1] < 0 || bz[1] > 1 || bz[3] < 0 || bz[3] > 1) {
			minY, maxY := cubicBezierYBounds(bz[1], bz[3])
			span := hi - lo
			lo, hi = lo+minY*span, hi+(maxY-1)*span
		}
	}
	return lo, hi, bounded
}

func animateMotionFloat(c *Ctx, kind rt.ChannelKind, initial, target float32, instant bool, spec rt.AnimSpec) Channel {
	if c == nil || c.v == nil || c.v.surf == nil {
		return Channel{val: target}
	}
	if instant {
		initial = target
	}
	sl, isNew := c.acquireMotionSlot(kind, initial)
	if sl == nil {
		return Channel{val: target}
	}
	specChanged := !isNew && ((kind == rt.ChanSpring && sl.springSpec != spec.Spring) || (kind == rt.ChanTransition && transitionSpecChanged(sl.transSpec, spec.Transition)))
	if instant {
		if !almostEqual32(sl.curVal, target) || !almostEqual32(sl.target, target) || specChanged {
			c.v.surf.SetChannel(sl.ch, target)
		}
		sl.curVal, sl.snapped = target, true
	} else if (isNew && !almostEqual32(initial, target)) || (!isNew && (!almostEqual32(sl.target, target) || sl.snapped || specChanged)) {
		c.v.surf.AnimateChannel(sl.ch, target, spec)
		sl.snapped = false
	}
	sl.target = target
	sl.springSpec = spec.Spring
	sl.transSpec = spec.Transition
	active := !instant && c.v.surf.ChannelBank().IsActive(sl.ch)
	if isNew || (!active && almostEqual32(sl.curVal, target)) {
		sl.minBound, sl.maxBound = min(initial, sl.curVal, target), max(initial, sl.curVal, target)
	} else {
		sl.minBound, sl.maxBound = min(sl.minBound, sl.curVal, target), max(sl.maxBound, sl.curVal, target)
	}
	lo, hi, bounded := animChannelBounds(spec, sl.minBound, sl.maxBound, false, false)
	return Channel{
		val:    sl.curVal,
		handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, bounded: bounded, hasTarget: true, ch: sl.ch, val: sl.curVal, target: target, lo: lo, hi: hi}),
		ch:     sl.ch,
	}
}

func cubicBezierYBounds(y1, y2 float32) (minY, maxY float32) {
	minY, maxY = 0, 1
	eval := func(u float64) {
		if u > 0 && u < 1 {
			omu := 1 - u
			y := float32(3*omu*omu*u*float64(y1) + 3*omu*u*u*float64(y2) + u*u*u)
			minY, maxY = min(minY, y), max(maxY, y)
		}
	}
	a := float64(3*y1 - 3*y2 + 1)
	b := float64(2 * (y2 - 2*y1))
	c := float64(y1)
	if math.Abs(a) < 1e-7 {
		if math.Abs(b) > 1e-7 {
			eval(-c / b)
		}
	} else if disc := b*b - 4*a*c; disc >= 0 {
		sq := math.Sqrt(disc)
		eval((-b - sq) / (2 * a))
		eval((-b + sq) / (2 * a))
	}
	return minY, maxY
}

// Spring returns an L1 GPU-driven Channel that springs toward target with spec.
// On first mount, it starts at from[0] if provided, otherwise at target.
func Spring(c *Ctx, target float32, spec SpringSpec, from ...float32) Channel {
	initial := target
	if len(from) > 0 {
		initial = from[0]
	}
	return animateMotionFloat(c, rt.ChanSpring, initial, target, spec.Instant, rt.AnimSpec{Kind: rt.ChanSpring, Spring: spec})
}

// Transition returns an L1 GPU-driven Channel that interpolates toward target with spec.
// On first mount, it starts at from[0] if provided, otherwise at target.
func Transition(c *Ctx, target float32, spec TransitionSpec, from ...float32) Channel {
	initial := target
	if len(from) > 0 {
		initial = from[0]
	}
	return animateMotionFloat(c, rt.ChanTransition, initial, target, spec.Instant, rt.AnimSpec{Kind: rt.ChanTransition, Transition: spec})
}

func tweenSpecSig(from float32, spec motion.TweenSpec, resetKey uint64) uint64 {
	const offset64 uint64 = 14695981039346656037
	const prime64 uint64 = 1099511628211
	h := offset64
	mix := func(v uint64) {
		h ^= v
		h *= prime64
	}
	mix(resetKey)
	mix(uint64(math.Float32bits(from)))
	mix(uint64(spec.Repeat))
	var flags uint64
	if spec.Reverse {
		flags |= 1
	}
	if spec.Instant {
		flags |= 2
	}
	if spec.Curve != nil {
		flags |= 4
	}
	flags |= uint64(spec.Cadence) << 8
	flags |= uint64(spec.CurveKind) << 16
	mix(flags)
	mix(uint64(math.Float32bits(spec.MaxFPS)))
	return h
}

func Tween(c *Ctx, active bool, from, to float32, spec motion.TweenSpec, resetKey uint64) Channel {
	if c == nil || c.v == nil || c.v.surf == nil {
		return Channel{val: from}
	}
	sl, isNew := c.acquireMotionSlot(rt.ChanTween, from)
	if sl == nil {
		return Channel{val: from}
	}
	sig := tweenSpecSig(from, spec, resetKey)
	if !active || spec.Instant {
		rest := from
		if active && spec.Instant {
			rest = to
		}
		if isNew || !almostEqual32(sl.curVal, rest) || !almostEqual32(sl.target, rest) {
			c.v.surf.SetChannel(sl.ch, rest)
			sl.curVal = rest
		}
		sl.target, sl.tweenReset, sl.tweenDur, sl.tweenDelay, sl.tweenBezier = rest, sig, spec.Duration, spec.Delay, spec.Bezier
	} else if isNew || sl.tweenReset != sig || sl.tweenDur != spec.Duration || sl.tweenDelay != spec.Delay || sl.tweenBezier != spec.Bezier || !almostEqual32(sl.target, to) {
		sl.target, sl.tweenReset, sl.tweenDur, sl.tweenDelay, sl.tweenBezier, sl.curVal = to, sig, spec.Duration, spec.Delay, spec.Bezier, from
		c.v.surf.SetChannel(sl.ch, from)
		c.v.surf.AnimateChannel(sl.ch, to, rt.AnimSpec{Kind: rt.ChanTween, Tween: spec})
	}
	lo, hi := min(from, to), max(from, to)
	bounded := true
	if spec.Curve != nil {
		bounded = false
	} else if spec.CurveKind == motion.CurveBezier {
		if bz := spec.Bezier; bz != ([4]float32{}) && (bz[1] < 0 || bz[1] > 1 || bz[3] < 0 || bz[3] > 1) {
			minY, maxY := cubicBezierYBounds(bz[1], bz[3])
			span := hi - lo
			lo, hi = lo+minY*span, hi+(maxY-1)*span
		}
	}
	return Channel{
		val:    sl.curVal,
		handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, bounded: bounded, hasTarget: true, ch: sl.ch, val: sl.curVal, target: sl.target, lo: lo, hi: hi}),
		ch:     sl.ch,
	}
}

type settleObserver struct {
	v         *Root
	ch        rt.ChannelID
	scope     scopeID
	target    float32
	hasTarget bool
	armed     bool
	fired     bool
	pending   bool
	disposed  bool
	fn        func()
}

func (o *settleObserver) unregister() {
	if o == nil || o.v == nil || !o.ch.Valid() {
		return
	}
	o.v.removeSettleCallback(o.ch, o)
	o.armed = false
	if o.v.surf != nil && len(o.v.settleCallbacks[o.ch]) == 0 {
		if _, hasScope := o.v.settleScopes[o.ch]; !hasScope {
			o.v.surf.SetChannelNotifySettle(o.ch, false)
		}
	}
}

func (o *settleObserver) Dispose() {
	if o == nil || o.v == nil {
		return
	}
	o.disposed = true
	if o.ch.Valid() {
		o.unregister()
		o.ch = 0
	}
}

func resolveScrollSettleTarget(fe floatExpr, curVal float32) (target float32, hasTarget, pendingAnim bool) {
	s := fe.scroll
	if s == nil {
		return curVal, false, false
	}
	ax := 0
	isProg := false
	switch fe.kind {
	case floatExprScrollX:
		ax = 0
	case floatExprScrollY:
		ax = 1
	case floatExprScrollProgressX:
		ax, isProg = 0, true
	case floatExprScrollProgressY:
		ax, isProg = 1, true
	default:
		return curVal, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendPos {
		t := s.pendP[ax]
		if isProg {
			if s.max[ax] > 0 {
				t = clamp01(t / s.max[ax])
			} else {
				t = 0
			}
		}
		return t, true, s.pendAnim
	}
	t := s.offset[ax]
	if isProg {
		if s.max[ax] > 0 {
			t = clamp01(t / s.max[ax])
		} else {
			t = 0
		}
	}
	return t, true, false
}

func OnSettle(c *Ctx, f Channel, fn func()) {
	if c == nil || c.v == nil || c.v.surf == nil {
		return
	}
	obs := Use(c, func(o *settleObserver) {
		o.v = c.v
		o.scope = c.curScope
	})
	obs.v = c.v
	obs.disposed = false
	obs.scope = c.curScope
	if fn == nil {
		obs.unregister()
		obs.ch, obs.fn, obs.armed, obs.fired, obs.hasTarget, obs.target = 0, nil, false, false, false, 0
		return
	}
	ch, curVal, ok := c.v.resolveLiveChannel(f, c)
	if !ok || !ch.Valid() {
		obs.unregister()
		obs.ch, obs.fn, obs.armed, obs.fired, obs.hasTarget, obs.target = 0, nil, false, false, false, 0
		return
	}
	target := curVal
	hasTarget := false
	pendingScrollAnim := false
	h := f.handle
	if h == 0 {
		h = uint32(ch)
	}
	if fe, found := c.floatExprAt(h); found {
		if fe.scroll != nil {
			target, hasTarget, pendingScrollAnim = resolveScrollSettleTarget(fe, curVal)
		} else if fe.hasTarget {
			target, hasTarget = fe.target, true
		}
	}
	if !hasTarget {
		for sc := c.curScope; sc != 0 && int(sc) < len(c.v.scopes); sc = c.v.scopes[sc].parent {
			if i := slices.IndexFunc(c.v.scopes[sc].motions, func(m motionSlot) bool { return m.ch == ch }); i >= 0 {
				m := c.v.scopes[sc].motions[i]
				if m.kind == rt.ChanSpring || m.kind == rt.ChanTransition || m.kind == rt.ChanTween {
					target, hasTarget = m.target, true
				}
				break
			}
		}
	}
	bank := c.v.surf.ChannelBank()
	bankActive := bank.IsActive(ch)
	active := bankActive || pendingScrollAnim
	if obs.ch != ch {
		obs.unregister()
		obs.v, obs.ch, obs.target, obs.hasTarget = c.v, ch, target, hasTarget
		obs.armed, obs.fired = false, false
	} else if (hasTarget && (!obs.hasTarget || !almostEqual32(obs.target, target))) || (active && obs.fired) {
		obs.unregister()
		obs.target, obs.hasTarget = target, hasTarget
		obs.armed, obs.fired = false, false
	}
	obs.fn = fn
	if obs.fired {
		return
	}
	if val, valid := bank.Value(ch); valid && !active && (!hasTarget || almostEqual32(val, obs.target)) {
		obs.fired = true
		if obs.armed {
			obs.unregister()
		}
		c.v.enqueueDeferredSettle(obs)
		return
	}
	if !obs.armed {
		obs.armed = true
		c.v.registerSettleCallback(ch, obs)
		if pendingScrollAnim && !bankActive {
			c.v.pendingSettleArms = append(c.v.pendingSettleArms, ch)
		} else {
			c.v.surf.SetChannelNotifySettle(ch, true)
		}
	}
}

func evalExprTarget(c *Ctx, op rt.ExprOp, argA, argB, argT Channel, va, vb float32) (float32, bool) {
	opTarget := func(f Channel, fb float32) (float32, bool, bool) {
		if f.ch == 0 && f.handle == 0 {
			return fb, false, true
		}
		h := f.handle
		if h == 0 {
			h = uint32(f.ch)
		}
		fe, found := c.floatExprAt(h)
		if !found {
			return f.val, false, false
		}
		if fe.scroll != nil {
			t, has, _ := resolveScrollSettleTarget(fe, fe.val)
			return t, true, has
		}
		if fe.hasTarget {
			return fe.target, true, true
		}
		return fe.val, true, false
	}
	tA, dynA, okA := opTarget(argA, va)
	tB, dynB, okB := opTarget(argB, vb)
	tT, dynT, okT := opTarget(argT, 0)
	if (!dynA && !dynB && !dynT) || !okA || !okB || !okT {
		return 0, false
	}
	switch op {
	case rt.ExprLerp:
		return tA + (tB-tA)*tT, true
	case rt.ExprClamp:
		return min(max(tT, tA), tB), true
	case rt.ExprSmoothstep:
		var u float32
		if tB != tA {
			u = clamp01((tT - tA) / (tB - tA))
		}
		return u * u * (3 - 2*u), true
	case rt.ExprAdd:
		return tA + tB, true
	case rt.ExprMul:
		return tA * tB, true
	case rt.ExprDiv:
		if tB == 0 {
			return 0, true
		}
		return tA / tB, true
	default:
		return 0, false
	}
}

func makeExprFloat(c *Ctx, op rt.ExprOp, argA, argB, argT Channel, valA, valB, cur float32) Channel {
	if c == nil || c.v == nil || c.v.surf == nil ||
		(argA.ch == 0 && argA.handle == 0 && argB.ch == 0 && argB.handle == 0 && argT.ch == 0 && argT.handle == 0) {
		return Channel{val: cur}
	}
	res := func(f Channel, fb float32) (rt.ChannelID, float32) {
		if ch, v, ok := c.v.resolveLiveChannel(f, c); ok {
			return ch, v
		}
		return 0, fb
	}
	chA, va := res(argA, valA)
	chB, vb := res(argB, valB)
	chT, _ := res(argT, 0)
	sl, _ := c.acquireMotionSlot(rt.ChanExpr, cur)
	if (!chA.Valid() && !chB.Valid() && !chT.Valid()) || sl == nil || !sl.ch.Valid() {
		return Channel{val: cur}
	}
	if sl.ch == chA || sl.ch == chB || sl.ch == chT {
		return Channel{val: cur}
	}
	c.v.surf.SetExpr(sl.ch, op, chA, chB, chT, va, vb)
	if live, ok := c.v.surf.ChannelBank().Value(sl.ch); ok {
		cur = live
	}
	sl.curVal = cur
	lo, hi, bounded := evalExprBounds(c, op, argA, argB, argT, va, vb)
	target, hasTarget := evalExprTarget(c, op, argA, argB, argT, va, vb)
	return Channel{
		val:    cur,
		handle: c.allocFloatExpr(floatExpr{kind: floatExprExpr, bounded: bounded, hasTarget: hasTarget, ch: sl.ch, exprOp: op, argA: argA.handle, argB: argB.handle, argT: argT.handle, valA: va, valB: vb, val: cur, target: target, lo: lo, hi: hi}),
		ch:     sl.ch,
	}
}

func evalExprBounds(c *Ctx, op rt.ExprOp, argA, argB, argT Channel, va, vb float32) (lo, hi float32, ok bool) {
	opBounds := func(f Channel, fb float32) (float32, float32, bool) {
		if f.ch == 0 && f.handle == 0 {
			return fb, fb, true
		}
		h := f.handle
		if h == 0 {
			h = uint32(f.ch)
		}
		fe, found := c.floatExprAt(h)
		if !found || !fe.bounded {
			return 0, 0, false
		}
		return fe.lo, fe.hi, true
	}
	loA, hiA, okA := opBounds(argA, va)
	loB, hiB, okB := opBounds(argB, vb)
	loT, hiT, okT := opBounds(argT, 0)
	switch op {
	case rt.ExprSmoothstep:
		lo, hi, ok = 0, 1, true
	case rt.ExprClamp:
		if !okA || !okB {
			return 0, 0, false
		}
		lo, hi, ok = min(loA, loB), max(hiA, hiB), true
		if okT {
			lo, hi = min(max(loT, lo), hi), min(max(hiT, lo), hi)
		}
	case rt.ExprLerp:
		if !okA || !okB || !okT {
			return 0, 0, false
		}
		v0, v1 := loA+(loB-loA)*loT, loA+(loB-loA)*hiT
		v2, v3 := hiA+(hiB-hiA)*loT, hiA+(hiB-hiA)*hiT
		v4, v5 := loA+(hiB-loA)*loT, loA+(hiB-loA)*hiT
		v6, v7 := hiA+(loB-hiA)*loT, hiA+(loB-hiA)*hiT
		lo = min(v0, v1, v2, v3, v4, v5, v6, v7)
		hi = max(v0, v1, v2, v3, v4, v5, v6, v7)
		ok = true
	case rt.ExprAdd:
		if !okA || !okB {
			return 0, 0, false
		}
		lo, hi, ok = loA+loB, hiA+hiB, true
	case rt.ExprMul:
		if !okA || !okB {
			return 0, 0, false
		}
		p0, p1, p2, p3 := loA*loB, loA*hiB, hiA*loB, hiA*hiB
		lo, hi, ok = min(p0, p1, p2, p3), max(p0, p1, p2, p3), true
	case rt.ExprDiv:
		if !okA || !okB || (loB <= 0 && hiB >= 0) {
			return 0, 0, false
		}
		q0, q1, q2, q3 := loA/loB, loA/hiB, hiA/loB, hiA/hiB
		lo, hi, ok = min(q0, q1, q2, q3), max(q0, q1, q2, q3), true
	}
	if !ok || math.IsNaN(float64(lo)) || math.IsNaN(float64(hi)) || math.IsInf(float64(lo), 0) || math.IsInf(float64(hi), 0) {
		return 0, 0, false
	}
	return lo, hi, true
}

func Lerp(c *Ctx, a, b float32, t Channel) Channel {
	return makeExprFloat(c, rt.ExprLerp, Channel{}, Channel{}, t, a, b, a+(b-a)*t.val)
}
func (f Channel) Clamp(c *Ctx, lo, hi float32) Channel {
	if lo > hi {
		lo, hi = hi, lo
	}
	return makeExprFloat(c, rt.ExprClamp, Channel{}, Channel{}, f, lo, hi, min(max(f.val, lo), hi))
}
func (f Channel) Smoothstep(c *Ctx, edge0, edge1 float32) Channel {
	var u float32
	if edge1 != edge0 {
		u = clamp01((f.val - edge0) / (edge1 - edge0))
	}
	return makeExprFloat(c, rt.ExprSmoothstep, Channel{}, Channel{}, f, edge0, edge1, u*u*(3-2*u))
}
func (f Channel) Mul(c *Ctx, k float32) Channel {
	return makeExprFloat(c, rt.ExprMul, f, Channel{}, Channel{}, f.val, k, f.val*k)
}
func (f Channel) Div(c *Ctx, d float32) Channel {
	var cur float32
	if d != 0 {
		cur = f.val / d
	}
	return makeExprFloat(c, rt.ExprDiv, f, Channel{}, Channel{}, f.val, d, cur)
}
func Div(c *Ctx, a, b Channel) Channel {
	var cur float32
	if b.val != 0 {
		cur = a.val / b.val
	}
	return makeExprFloat(c, rt.ExprDiv, a, b, Channel{}, a.val, b.val, cur)
}
func Recip(c *Ctx, f Channel) Channel {
	var cur float32
	if f.val != 0 {
		cur = 1 / f.val
	}
	return makeExprFloat(c, rt.ExprDiv, Channel{val: 1}, f, Channel{}, 1, f.val, cur)
}
func (f Channel) Add(c *Ctx, d float32) Channel {
	return makeExprFloat(c, rt.ExprAdd, f, Channel{}, Channel{}, f.val, d, f.val+d)
}
func mulChannels(c *Ctx, a, b Channel) Channel {
	return makeExprFloat(c, rt.ExprMul, a, b, Channel{}, a.val, b.val, a.val*b.val)
}
func addChannels(c *Ctx, a, b Channel) Channel {
	return makeExprFloat(c, rt.ExprAdd, a, b, Channel{}, a.val, b.val, a.val+b.val)
}
func (f Channel) Remap(c *Ctx, inMin, inMax, outMin, outMax float32) Channel {
	if inMax == inMin {
		return Channel{val: outMin}
	}
	return f.Add(c, -inMin).Mul(c, (outMax-outMin)/(inMax-inMin)).Add(c, outMin)
}

func (v *Root) resolveLiveChannel(f Channel, ctx *Ctx) (rt.ChannelID, float32, bool) {
	if v == nil || v.surf == nil {
		return 0, f.val, false
	}
	bank := v.surf.ChannelBank()
	if f.ch.Valid() {
		if bank != nil {
			if val, ok := bank.Value(f.ch); ok {
				return f.ch, val, true
			}
		}
		return 0, f.val, false
	}
	if ch, feVal, ok := v.resolveFloatChannel(f, ctx); ok {
		if bank != nil {
			if val, valid := bank.Value(ch); valid {
				return ch, val, true
			}
		}
		return ch, feVal, true
	}
	return 0, f.val, false
}

func (v *Root) resolveFloatChannel(f Channel, ctx *Ctx) (rt.ChannelID, float32, bool) {
	if v == nil || v.surf == nil {
		return 0, f.val, false
	}
	if f.ch.Valid() {
		if val, ok := v.surf.ChannelBank().Value(f.ch); ok {
			return f.ch, val, true
		}
		return 0, f.val, false
	}
	if f.handle == 0 || ctx == nil {
		return 0, f.val, false
	}
	fe, ok := ctx.floatExprAt(f.handle)
	if !ok {
		return 0, f.val, false
	}
	ch := fe.ch
	if fe.scroll != nil && (fe.kind == floatExprScrollX || fe.kind == floatExprScrollY) {
		fe.scroll.ensureChannels(v, false)
		ch = fe.scroll.ch[int(fe.kind-floatExprScrollX)/2]
	} else if fe.scroll != nil && (fe.kind == floatExprScrollProgressX || fe.kind == floatExprScrollProgressY) {
		fe.scroll.ensureChannels(v, true)
		ch = fe.scroll.progCh[int(fe.kind-floatExprScrollProgressX)/2]
	}
	if !ch.Valid() {
		return 0, f.val, false
	}
	if val, valid := v.surf.ChannelBank().Value(ch); valid {
		return ch, val, true
	}
	return 0, f.val, false
}

func (v *Root) resolveColorChannel(col Color, ctx *Ctx) (rt.ChannelID, [4]float32, [4]float32, bool) {
	chHandle := col.exprHandle()
	if chHandle == 0 || ctx == nil || v == nil || v.surf == nil {
		p := col.Premul()
		return 0, p, p, false
	}
	ce, ok := ctx.colorExprAt(chHandle)
	if !ok {
		p := col.Premul()
		return 0, p, p, false
	}
	if ce.kind == colorExprMix {
		if ch, _, okCh := v.resolveFloatChannel(ce.mixFloat, ctx); okCh {
			return ch, ce.baseLit, ce.mixLit, true
		}
	}
	return 0, ce.baseLit, ce.baseLit, false
}
