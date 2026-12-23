package devparam

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Scalar constrains all scalar types (including user-defined named types with
// matching underlying types) that can be live-patched in Tier 0.
type Scalar interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64 | ~string | ~bool
}

// Patch describes a typed runtime override for one instrumented literal slot.
type Patch struct {
	ID    uint32 `json:"id"`
	Kind  string `json:"kind"` // "int", "uint", "float", "string", "bool"
	Value string `json:"val"`
}

type paramValue struct {
	kind string
	i64  int64
	u64  uint64
	f64  float64
	str  string
	b    bool
}

type paramSlot struct {
	liveInView  atomic.Bool
	hasOverride atomic.Bool
	override    atomic.Pointer[paramValue]
}

type paramTable struct {
	slots []*paramSlot
}

type listenerEntry struct {
	id uint64
	fn func()
}

type buildDepthSlot struct {
	gid   uint64
	depth int32
}

var (
	tbl atomic.Pointer[paramTable]

	// Per-goroutine build depth isolation so concurrent view builds / ui.Use
	// suspensions on separate goroutines cannot clobber each other or pollute
	// slot.liveInView. Fixed inline slots keep up to 8 concurrent builders
	// completely allocation-free.
	activeBuilders atomic.Int32
	depthMu        sync.Mutex
	depthSlots     [8]buildDepthSlot
	depthOverflow  map[uint64]int32
	stackBufPool   = sync.Pool{
		New: func() any {
			return new([64]byte)
		},
	}

	mu        sync.Mutex
	nextSubID uint64
	listeners []listenerEntry
)

func curGoroutineID() uint64 {
	bp := stackBufPool.Get().(*[64]byte)
	n := runtime.Stack(bp[:], false)
	var id uint64
	const prefix = "goroutine "
	if n > len(prefix) {
		for i := len(prefix); i < n; i++ {
			c := bp[i]
			if c < '0' || c > '9' {
				break
			}
			id = id*10 + uint64(c-'0')
		}
	}
	stackBufPool.Put(bp)
	return id
}

func isCurGoroutineBuilding() bool {
	gid := curGoroutineID()
	if gid == 0 {
		return false
	}
	depthMu.Lock()
	for i := range depthSlots {
		if depthSlots[i].gid == gid {
			ok := depthSlots[i].depth > 0
			depthMu.Unlock()
			return ok
		}
	}
	ok := depthOverflow[gid] > 0
	depthMu.Unlock()
	return ok
}

// Registered reports whether a Tier 0 DevParam table has been installed in this process.
func Registered() bool { return tbl.Load() != nil }

// EnterBuild marks the start of an active retained UI build pass on the current
// goroutine so DevParam calls encountered inside it are eligible for Tier 0 hot-patching.
func EnterBuild() {
	gid := curGoroutineID()
	if gid == 0 {
		return
	}
	depthMu.Lock()
	freeIdx := -1
	for i := range depthSlots {
		if depthSlots[i].gid == gid {
			if depthSlots[i].depth == 0 {
				activeBuilders.Add(1)
			}
			depthSlots[i].depth++
			depthMu.Unlock()
			return
		}
		if freeIdx < 0 && depthSlots[i].gid == 0 {
			freeIdx = i
		}
	}
	if d, ok := depthOverflow[gid]; ok {
		if d == 0 {
			activeBuilders.Add(1)
		}
		depthOverflow[gid] = d + 1
		depthMu.Unlock()
		return
	}
	if freeIdx >= 0 {
		depthSlots[freeIdx] = buildDepthSlot{gid: gid, depth: 1}
	} else {
		if depthOverflow == nil {
			depthOverflow = make(map[uint64]int32, 4)
		}
		depthOverflow[gid] = 1
	}
	activeBuilders.Add(1)
	depthMu.Unlock()
}

// ExitBuild marks the end of an active retained UI build pass on the current goroutine.
func ExitBuild() {
	gid := curGoroutineID()
	if gid == 0 {
		return
	}
	depthMu.Lock()
	for i := range depthSlots {
		if depthSlots[i].gid == gid {
			if depthSlots[i].depth > 1 {
				depthSlots[i].depth--
			} else {
				if depthSlots[i].depth > 0 {
					activeBuilders.Add(-1)
				}
				depthSlots[i] = buildDepthSlot{}
			}
			depthMu.Unlock()
			return
		}
	}
	if d, ok := depthOverflow[gid]; ok {
		if d > 1 {
			depthOverflow[gid] = d - 1
		} else {
			if d > 0 {
				activeBuilders.Add(-1)
			}
			delete(depthOverflow, gid)
		}
	}
	depthMu.Unlock()
}

// SuspendBuild temporarily zeroes build depth on the current goroutine (for example
// inside ui.Use mount-only initializers) and returns the previous depth.
func SuspendBuild() int32 {
	gid := curGoroutineID()
	if gid == 0 {
		return 0
	}
	depthMu.Lock()
	for i := range depthSlots {
		if depthSlots[i].gid == gid {
			prev := depthSlots[i].depth
			if prev > 0 {
				activeBuilders.Add(-1)
			}
			depthSlots[i] = buildDepthSlot{}
			depthMu.Unlock()
			return prev
		}
	}
	if prev, ok := depthOverflow[gid]; ok {
		if prev > 0 {
			activeBuilders.Add(-1)
		}
		delete(depthOverflow, gid)
		depthMu.Unlock()
		return prev
	}
	depthMu.Unlock()
	return 0
}

// RestoreBuild restores build depth previously returned by SuspendBuild on the current goroutine.
func RestoreBuild(prev int32) {
	if prev <= 0 {
		return
	}
	gid := curGoroutineID()
	if gid == 0 {
		return
	}
	depthMu.Lock()
	freeIdx := -1
	for i := range depthSlots {
		if depthSlots[i].gid == gid {
			if depthSlots[i].depth == 0 {
				activeBuilders.Add(1)
			}
			depthSlots[i].depth += prev
			depthMu.Unlock()
			return
		}
		if freeIdx < 0 && depthSlots[i].gid == 0 {
			freeIdx = i
		}
	}
	if d, ok := depthOverflow[gid]; ok {
		if d == 0 {
			activeBuilders.Add(1)
		}
		depthOverflow[gid] = d + prev
		depthMu.Unlock()
		return
	}
	if freeIdx >= 0 {
		depthSlots[freeIdx] = buildDepthSlot{gid: gid, depth: prev}
	} else {
		if depthOverflow == nil {
			depthOverflow = make(map[uint64]int32, 4)
		}
		depthOverflow[gid] = prev
	}
	activeBuilders.Add(1)
	depthMu.Unlock()
}

// Get reads a live-patchable literal slot indexed by id, returning any active
// runtime override converted to T, or def when unpatched.
func Get[T Scalar](id uint32, def T) T {
	idx := int(id)
	if idx <= 0 {
		return def
	}
	cur := tbl.Load()
	var slot *paramSlot
	if cur != nil && idx < len(cur.slots) {
		slot = cur.slots[idx]
	}
	if slot == nil {
		slot = ensureSlot(id)
	}
	if !slot.liveInView.Load() && activeBuilders.Load() > 0 && isCurGoroutineBuilding() {
		slot.liveInView.Store(true)
	}
	if !slot.hasOverride.Load() {
		return def
	}
	ov := slot.override.Load()
	if ov == nil {
		return def
	}
	return convertValue(*ov, def)
}

func ensureSlot(id uint32) *paramSlot {
	mu.Lock()
	defer mu.Unlock()
	cur := tbl.Load()
	if cur != nil && int(id) < len(cur.slots) && cur.slots[id] != nil {
		return cur.slots[id]
	}
	need := int(id) + 1
	oldLen := 0
	if cur != nil {
		oldLen = len(cur.slots)
	}
	newCap := max(64, max(oldLen*2, need))
	nextSlots := make([]*paramSlot, newCap)
	if cur != nil {
		copy(nextSlots, cur.slots)
	}
	for i := 1; i < len(nextSlots); i++ {
		if nextSlots[i] == nil {
			nextSlots[i] = &paramSlot{}
		}
	}
	nextTbl := &paramTable{slots: nextSlots}
	tbl.Store(nextTbl)
	return nextSlots[id]
}

// OnChange registers fn to be invoked whenever Tier 0 patches are applied.
// Returns an idempotent unregister function.
func OnChange(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	mu.Lock()
	nextSubID++
	id := nextSubID
	listeners = append(listeners, listenerEntry{id: id, fn: fn})
	mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			for i := range listeners {
				if listeners[i].id == id {
					listeners = slices.Delete(listeners, i, i+1)
					break
				}
			}
			mu.Unlock()
		})
	}
}

// ApplyPatches atomically validates and applies patches to active UI-build
// DevParam slots. If any target slot is missing or has never been evaluated
// inside a View build pass, no slots are modified and stale=true is returned so
// the supervisor can promote seamlessly to a Tier 1 rebuild.
func ApplyPatches(patches []Patch) (applied int, stale bool, reason string) {
	if len(patches) == 0 {
		return 0, false, ""
	}
	parsed := make([]paramValue, len(patches))
	for i, p := range patches {
		if p.ID == 0 {
			return 0, true, "slot 0 is invalid"
		}
		v, err := parsePatch(p)
		if err != nil {
			return 0, true, fmt.Sprintf("slot %d invalid %s value: %v", p.ID, p.Kind, err)
		}
		parsed[i] = v
	}

	mu.Lock()
	cur := tbl.Load()
	if cur == nil {
		mu.Unlock()
		return 0, true, fmt.Sprintf("slot %d not initialized in view", patches[0].ID)
	}
	for _, p := range patches {
		idx := int(p.ID)
		if idx < 0 || idx >= len(cur.slots) || cur.slots[idx] == nil {
			mu.Unlock()
			return 0, true, fmt.Sprintf("slot %d not present in binary", p.ID)
		}
		if !cur.slots[idx].liveInView.Load() {
			mu.Unlock()
			return 0, true, fmt.Sprintf("slot %d not on active view render path", p.ID)
		}
	}
	for i, p := range patches {
		slot := cur.slots[p.ID]
		val := parsed[i]
		slot.override.Store(&val)
		slot.hasOverride.Store(true)
	}
	snapListeners := append([]listenerEntry(nil), listeners...)
	mu.Unlock()

	for _, l := range snapListeners {
		if l.fn != nil {
			l.fn()
		}
	}
	return len(patches), false, ""
}

// Reset clears all active DevParam overrides and build-liveness flags.
func Reset() {
	mu.Lock()
	if cur := tbl.Load(); cur != nil {
		for _, s := range cur.slots {
			if s != nil {
				s.hasOverride.Store(false)
				s.override.Store(nil)
				s.liveInView.Store(false)
			}
		}
	}
	depthMu.Lock()
	clear(depthSlots[:])
	clear(depthOverflow)
	activeBuilders.Store(0)
	depthMu.Unlock()
	mu.Unlock()
}

func parsePatch(p Patch) (paramValue, error) {
	switch p.Kind {
	case "int":
		v, err := strconv.ParseInt(p.Value, 0, 64)
		if err != nil {
			return paramValue{}, err
		}
		return paramValue{kind: "int", i64: v}, nil
	case "uint":
		v, err := strconv.ParseUint(p.Value, 0, 64)
		if err != nil {
			return paramValue{}, err
		}
		return paramValue{kind: "uint", u64: v}, nil
	case "float":
		v, err := strconv.ParseFloat(p.Value, 64)
		if err != nil {
			return paramValue{}, err
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return paramValue{}, errors.New("non-finite float")
		}
		return paramValue{kind: "float", f64: v}, nil
	case "string":
		return paramValue{kind: "string", str: p.Value}, nil
	case "bool":
		v, err := strconv.ParseBool(p.Value)
		if err != nil {
			return paramValue{}, err
		}
		return paramValue{kind: "bool", b: v}, nil
	default:
		return paramValue{}, fmt.Errorf("unknown kind %q", p.Kind)
	}
}

func (v paramValue) asInt64() (int64, bool) {
	switch v.kind {
	case "int":
		return v.i64, true
	case "uint":
		if v.u64 <= math.MaxInt64 {
			return int64(v.u64), true
		}
		return 0, false
	case "float":
		if v.f64 == math.Trunc(v.f64) && v.f64 >= -math.Ldexp(1, 63) && v.f64 < math.Ldexp(1, 63) {
			return int64(v.f64), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func (v paramValue) asUint64() (uint64, bool) {
	switch v.kind {
	case "uint":
		return v.u64, true
	case "int":
		if v.i64 >= 0 {
			return uint64(v.i64), true
		}
		return 0, false
	case "float":
		if v.f64 >= 0 && v.f64 == math.Trunc(v.f64) && v.f64 < math.Ldexp(1, 64) {
			return uint64(v.f64), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func (v paramValue) asFloat64() (float64, bool) {
	switch v.kind {
	case "float":
		return v.f64, true
	case "int":
		return float64(v.i64), true
	case "uint":
		return float64(v.u64), true
	default:
		return 0, false
	}
}

func convertValue[T Scalar](ov paramValue, def T) T {
	// Zero-alloc fast path for all built-in scalar types.
	switch d := any(def).(type) {
	case int:
		if x, ok := ov.asInt64(); ok && x >= math.MinInt && x <= math.MaxInt {
			return any(int(x)).(T)
		}
		return any(d).(T)
	case int8:
		if x, ok := ov.asInt64(); ok && x >= math.MinInt8 && x <= math.MaxInt8 {
			return any(int8(x)).(T)
		}
		return any(d).(T)
	case int16:
		if x, ok := ov.asInt64(); ok && x >= math.MinInt16 && x <= math.MaxInt16 {
			return any(int16(x)).(T)
		}
		return any(d).(T)
	case int32:
		if x, ok := ov.asInt64(); ok && x >= math.MinInt32 && x <= math.MaxInt32 {
			return any(int32(x)).(T)
		}
		return any(d).(T)
	case int64:
		if x, ok := ov.asInt64(); ok {
			return any(x).(T)
		}
		return any(d).(T)
	case uint:
		if x, ok := ov.asUint64(); ok && x <= math.MaxUint {
			return any(uint(x)).(T)
		}
		return any(d).(T)
	case uint8:
		if x, ok := ov.asUint64(); ok && x <= math.MaxUint8 {
			return any(uint8(x)).(T)
		}
		return any(d).(T)
	case uint16:
		if x, ok := ov.asUint64(); ok && x <= math.MaxUint16 {
			return any(uint16(x)).(T)
		}
		return any(d).(T)
	case uint32:
		if x, ok := ov.asUint64(); ok && x <= math.MaxUint32 {
			return any(uint32(x)).(T)
		}
		return any(d).(T)
	case uint64:
		if x, ok := ov.asUint64(); ok {
			return any(x).(T)
		}
		return any(d).(T)
	case uintptr:
		if x, ok := ov.asUint64(); ok {
			return any(uintptr(x)).(T)
		}
		return any(d).(T)
	case float32:
		if f, ok := ov.asFloat64(); ok {
			f32 := float32(f)
			if !math.IsInf(float64(f32), 0) && !math.IsNaN(float64(f32)) {
				return any(f32).(T)
			}
		}
		return any(d).(T)
	case float64:
		if f, ok := ov.asFloat64(); ok {
			return any(f).(T)
		}
		return any(d).(T)
	case string:
		if ov.kind == "string" {
			return any(ov.str).(T)
		}
		return any(d).(T)
	case bool:
		if ov.kind == "bool" {
			return any(ov.b).(T)
		}
		return any(d).(T)
	}

	// Fallback for named scalar types (~int, ~uint32, ~float32, ~string, ~bool).
	out := def
	rv := reflect.ValueOf(&out).Elem()
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if x, ok := ov.asInt64(); ok && !rv.OverflowInt(x) {
			rv.SetInt(x)
			return out
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if x, ok := ov.asUint64(); ok && !rv.OverflowUint(x) {
			rv.SetUint(x)
			return out
		}
	case reflect.Float32, reflect.Float64:
		if f, ok := ov.asFloat64(); ok && !rv.OverflowFloat(f) {
			rv.SetFloat(f)
			return out
		}
	case reflect.String:
		if ov.kind == "string" {
			rv.SetString(ov.str)
			return out
		}
	case reflect.Bool:
		if ov.kind == "bool" {
			rv.SetBool(ov.b)
			return out
		}
	}
	return def
}

// HandleCtlCommand handles the `devparam` raw ctl command for Tier 0 live patching.
func HandleCtlCommand(args []string, rawArgs string) (any, error) {
	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "patch":
		payload := rawArgs
		if idx := strings.IndexAny(payload, " \t"); idx >= 0 {
			payload = strings.TrimSpace(payload[idx+1:])
		} else {
			payload = ""
		}
		if payload == "" {
			return nil, errors.New("usage: devparam patch <json-array>")
		}
		var patches []Patch
		if err := json.Unmarshal([]byte(payload), &patches); err != nil {
			return nil, fmt.Errorf("invalid devparam JSON: %w", err)
		}
		applied, stale, reason := ApplyPatches(patches)
		return map[string]any{
			"applied": applied,
			"stale":   stale,
			"reason":  reason,
		}, nil
	case "reset":
		Reset()
		return map[string]bool{"reset": true}, nil
	default:
		return nil, errors.New("usage: devparam <patch <json>|reset>")
	}
}
