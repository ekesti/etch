package devparam

import (
	"math"
	"testing"
	"time"
)

func TestDevParamBasicAndNamedTypes(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	type myWeight int32
	type myRatio float32
	type myLabel string
	type myFlag bool

	EnterBuild()
	_ = Get[int](1, 10)
	_ = Get[float32](2, 1.5)
	_ = Get[uint32](3, 0x112233)
	_ = Get[string](4, "hello")
	_ = Get[bool](5, false)
	_ = Get[myWeight](6, 400)
	_ = Get[myRatio](7, 0.25)
	_ = Get[myLabel](8, "init")
	_ = Get[myFlag](9, false)
	_ = Get[time.Duration](10, 50*time.Millisecond)
	ExitBuild()

	applied, stale, reason := ApplyPatches([]Patch{
		{ID: 1, Kind: "int", Value: "-42"},
		{ID: 2, Kind: "int", Value: "12"},
		{ID: 3, Kind: "uint", Value: "0xFF8800"},
		{ID: 4, Kind: "string", Value: "world\nline"},
		{ID: 5, Kind: "bool", Value: "true"},
		{ID: 6, Kind: "int", Value: "700"},
		{ID: 7, Kind: "float", Value: "0.75"},
		{ID: 8, Kind: "string", Value: "updated"},
		{ID: 9, Kind: "bool", Value: "true"},
		{ID: 10, Kind: "int", Value: "150000000"},
	})
	if stale || applied != 10 || reason != "" {
		t.Fatalf("ApplyPatches failed: applied=%d stale=%v reason=%q", applied, stale, reason)
	}

	if got := Get[int](1, 10); got != -42 {
		t.Fatalf("slot 1 = %d, want -42", got)
	}
	if got := Get[float32](2, 1.5); math.Abs(float64(got-12)) > 1e-6 {
		t.Fatalf("slot 2 = %v, want 12", got)
	}
	if got := Get[uint32](3, 0x112233); got != 0xFF8800 {
		t.Fatalf("slot 3 = %#x, want 0xff8800", got)
	}
	if got := Get[string](4, "hello"); got != "world\nline" {
		t.Fatalf("slot 4 = %q, want %q", got, "world\nline")
	}
	if got := Get[bool](5, false); !got {
		t.Fatal("slot 5 = false, want true")
	}
	if got := Get[myWeight](6, 400); got != 700 {
		t.Fatalf("slot 6 = %d, want 700", got)
	}
	if got := Get[myRatio](7, 0.25); got != 0.75 {
		t.Fatalf("slot 7 = %v, want 0.75", got)
	}
	if got := Get[myLabel](8, "init"); got != "updated" {
		t.Fatalf("slot 8 = %q, want updated", got)
	}
	if got := Get[myFlag](9, false); !got {
		t.Fatal("slot 9 = false, want true")
	}
	if got := Get[time.Duration](10, 50*time.Millisecond); got != 150*time.Millisecond {
		t.Fatalf("slot 10 = %v, want 150ms", got)
	}
	if got := Get[int8](1, 5); got != -42 {
		t.Fatalf("int8 conversion = %d, want -42", got)
	}
}

func TestDevParamAtomicStaleRejection(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	EnterBuild()
	_ = Get[int](1, 10)
	ExitBuild()
	_ = Get[int](2, 99)

	changes := 0
	unsub := OnChange(func() { changes++ })
	defer unsub()

	applied, stale, reason := ApplyPatches([]Patch{
		{ID: 1, Kind: "int", Value: "25"},
		{ID: 2, Kind: "int", Value: "123"},
	})
	if !stale || applied != 0 || reason == "" {
		t.Fatalf("expected atomic stale rejection, got applied=%d stale=%v reason=%q", applied, stale, reason)
	}
	if changes != 0 {
		t.Fatalf("expected 0 change notifications on rejected batch, got %d", changes)
	}
	if got := Get[int](1, 10); got != 10 {
		t.Fatalf("slot 1 mutated despite atomic batch rejection: got %d, want 10", got)
	}

	_, stale, _ = ApplyPatches([]Patch{{ID: 9999, Kind: "int", Value: "1"}})
	if !stale {
		t.Fatal("expected missing high slot to report stale=true")
	}
}

func BenchmarkDevParamGetUnpatched(b *testing.B) {
	Reset()
	b.Cleanup(Reset)
	EnterBuild()
	_ = Get[float32](1, 16)
	ExitBuild()

	b.ReportAllocs()
	b.ResetTimer()
	var sink float32
	for i := 0; i < b.N; i++ {
		sink += Get[float32](1, 16)
	}
	_ = sink
}

func BenchmarkDevParamGetPatched(b *testing.B) {
	Reset()
	b.Cleanup(Reset)
	EnterBuild()
	_ = Get[float32](1, 16)
	ExitBuild()
	_, _, _ = ApplyPatches([]Patch{{ID: 1, Kind: "float", Value: "24"}})

	b.ReportAllocs()
	b.ResetTimer()
	var sink float32
	for i := 0; i < b.N; i++ {
		sink += Get[float32](1, 16)
	}
	_ = sink
}

func TestPROBE11Float64BoundsAndPerGoroutineIsolation(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	// 1. IEEE-754 float64(math.MaxInt64) == 2^63 and float64(math.MaxUint64) == 2^64 must NOT overflow.
	if v, ok := (paramValue{kind: "float", f64: math.Ldexp(1, 63)}).asInt64(); ok {
		t.Fatalf("asInt64 accepted 2^63 and returned %d", v)
	}
	if v, ok := (paramValue{kind: "float", f64: -math.Ldexp(1, 63)}).asInt64(); !ok || v != math.MinInt64 {
		t.Fatalf("asInt64(-2^63) = (%d, %v), want (%d, true)", v, ok, int64(math.MinInt64))
	}
	if v, ok := (paramValue{kind: "float", f64: math.Ldexp(1, 64)}).asUint64(); ok {
		t.Fatalf("asUint64 accepted 2^64 and returned %d", v)
	}

	// 2. Per-goroutine buildDepth isolation: while goroutine A is inside EnterBuild,
	//    goroutine B calling SuspendBuild + Get(slot 20) MUST NOT mark slot 20 liveInView,
	//    and A exiting during B's suspension MUST NOT leak activeBuilders or clobber B's depth.
	aInBuild := make(chan struct{})
	bDoneSuspended := make(chan struct{})
	aExited := make(chan struct{})
	bDone := make(chan struct{})

	go func() {
		EnterBuild()
		_ = Get[int](10, 1)
		close(aInBuild)
		<-bDoneSuspended
		ExitBuild()
		close(aExited)
	}()

	go func() {
		defer close(bDone)
		<-aInBuild
		EnterBuild()
		prev := SuspendBuild()
		// Inside B's ui.Use mount init while A is STILL building: slot 20 must stay non-live!
		_ = Get[int](20, 2)
		close(bDoneSuspended)
		<-aExited
		RestoreBuild(prev)
		// Now B is back in build: slot 21 must become live!
		_ = Get[int](21, 3)
		ExitBuild()
	}()

	<-bDone

	// Slot 10 and 21 must be patchable; slot 20 must be rejected as stale (not liveInView)!
	if applied, stale, reason := ApplyPatches([]Patch{{ID: 10, Kind: "int", Value: "11"}, {ID: 21, Kind: "int", Value: "33"}}); stale || applied != 2 {
		t.Fatalf("expected slots 10 & 21 live: applied=%d stale=%v reason=%q", applied, stale, reason)
	}
	if _, stale, _ := ApplyPatches([]Patch{{ID: 20, Kind: "int", Value: "22"}}); !stale {
		t.Fatal("slot 20 evaluated under SuspendBuild while another goroutine was building leaked into liveInView!")
	}
	if activeBuilders.Load() != 0 {
		t.Fatalf("activeBuilders leaked: got %d, want 0", activeBuilders.Load())
	}

	// Unmatched ExitBuild must never drive activeBuilders negative.
	ExitBuild()
	if activeBuilders.Load() != 0 {
		t.Fatalf("unmatched ExitBuild corrupted activeBuilders: got %d", activeBuilders.Load())
	}
}
