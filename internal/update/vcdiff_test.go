package update

import (
	"bytes"
	"encoding/binary"
	"hash/adler32"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestVCDIFFIntegers(t *testing.T) {
	for _, tc := range []struct {
		v    uint64
		want []byte
	}{
		{0, []byte{0x00}},
		{127, []byte{0x7F}},
		{128, []byte{0x81, 0x00}},
		{16383, []byte{0xFF, 0x7F}},
		{16384, []byte{0x81, 0x80, 0x00}},
	} {
		got := appendVCDInt(nil, tc.v)
		if !bytes.Equal(got, tc.want) {
			t.Errorf("appendVCDInt(%d) = %x, want %x", tc.v, got, tc.want)
		}
		v, err := readVCDInt(bytes.NewReader(got))
		if err != nil || v != tc.v {
			t.Errorf("readVCDInt(%x) = %d, %v", got, v, err)
		}
	}
}

func TestVCDIFFEncodeDecode(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	random := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(r.Uint32())
		}
		return b
	}
	base := random(200_000)
	edited := slices.Clone(base)
	for range 500 {
		edited[r.IntN(len(edited))] += byte(1 + r.IntN(3))
	}
	edited = slices.Concat(edited[100_000:150_000], random(3000), edited[:100_000], edited[160_000:])
	cases := []struct {
		name     string
		old, new []byte
	}{
		{"empty", nil, nil},
		{"from empty", nil, []byte("hello")},
		{"to empty", []byte("hello"), nil},
		{"same", base, base},
		{"edited", base, edited},
		{"unrelated", random(5000), random(7000)},
		{"zeros", make([]byte, 100_000), append(make([]byte, 50_000), 1)},
	}
	for _, c := range cases {
		patch := EncodeVCDIFF(c.old, c.new)
		var out bytes.Buffer
		if err := DecodeVCDIFF(&out, int64(len(c.new)), bytes.NewReader(c.old), int64(len(c.old)), bytes.NewReader(patch)); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !bytes.Equal(out.Bytes(), c.new) {
			t.Fatalf("%s: patching made %d bytes that differ from %d", c.name, out.Len(), len(c.new))
		}
		if c.name == "edited" && len(patch) > len(c.new)/10 {
			t.Errorf("edited VCDIFF patch takes %d bytes, for %d", len(patch), len(c.new))
		}
	}
}

func TestVCDIFFShiftedMatch(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	x := make([]byte, 1<<20)
	for i := range x {
		x[i] = byte(r.Uint32())
	}
	near := slices.Clone(x)
	near[0]++
	near[len(near)-1]++
	head := []byte("a header found once in the old file")
	old, new := slices.Concat(x, head, near), slices.Concat(head, x)
	done := make(chan []byte, 1)
	go func() { done <- EncodeVCDIFF(old, new) }()
	var patch []byte
	select {
	case patch = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("EncodeVCDIFF takes too long")
	}
	var out bytes.Buffer
	if err := DecodeVCDIFF(&out, int64(len(new)), bytes.NewReader(old), int64(len(old)), bytes.NewReader(patch)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), new) {
		t.Fatal("patching made bytes that differ from new")
	}
}

func TestVCDIFFStandardRawVectorAndAdler32(t *testing.T) {
	old := []byte("abcdef")
	want := []byte("abcdxxxx")

	build := func(adler uint32, withAdler bool) []byte {
		var winBody bytes.Buffer
		winBody.Write(appendVCDInt(nil, uint64(len(want))))
		winBody.WriteByte(0)                // delta indicator
		winBody.Write(appendVCDInt(nil, 1)) // dataLen = 1 ('x')
		winBody.Write(appendVCDInt(nil, 3)) // instLen = 3
		winBody.Write(appendVCDInt(nil, 1)) // addrLen = 1
		winBody.WriteByte('x')
		winBody.WriteByte(vcdSingleCOPY[0][4])
		winBody.WriteByte(0) // RUN
		winBody.Write(appendVCDInt(nil, 4))
		winBody.Write(appendVCDInt(nil, 0))
		if withAdler {
			var cs [4]byte
			binary.BigEndian.PutUint32(cs[:], adler)
			winBody.Write(cs[:])
		}

		var raw bytes.Buffer
		raw.Write(vcdiffMagic[:])
		raw.WriteByte(0)
		ind := byte(vcdSource)
		if withAdler {
			ind |= vcdAdler32
		}
		raw.WriteByte(ind)
		raw.Write(appendVCDInt(nil, uint64(len(old))))
		raw.Write(appendVCDInt(nil, 0))
		raw.Write(appendVCDInt(nil, uint64(winBody.Len())))
		raw.Write(winBody.Bytes())
		return raw.Bytes()
	}

	var out bytes.Buffer
	if err := DecodeVCDIFF(&out, int64(len(want)), bytes.NewReader(old), int64(len(old)), bytes.NewReader(build(0, false))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("DecodeVCDIFF = %q, want %q", out.String(), want)
	}

	out.Reset()
	if err := DecodeVCDIFF(&out, int64(len(want)), bytes.NewReader(old), int64(len(old)), bytes.NewReader(build(adler32.Checksum(want), true))); err != nil {
		t.Fatalf("DecodeVCDIFF with valid adler32: %v", err)
	}
	if err := DecodeVCDIFF(&out, int64(len(want)), bytes.NewReader(old), int64(len(old)), bytes.NewReader(build(adler32.Checksum(want)^1, true))); err == nil {
		t.Fatal("DecodeVCDIFF accepted invalid adler32 checksum")
	}
}

func FuzzDecodeVCDIFF(f *testing.F) {
	f.Add([]byte("old file"), EncodeVCDIFF([]byte("old file"), []byte("new file, longer")))
	f.Add([]byte("old file"), EncodeVCDIFF([]byte("old file, longer"), []byte("new file, longer")))
	f.Fuzz(func(t *testing.T, old, patch []byte) {
		var out bytes.Buffer
		const size = 16
		err := DecodeVCDIFF(&out, size, bytes.NewReader(old), int64(len(old)), bytes.NewReader(patch))
		if out.Len() > size || (err == nil && out.Len() != size) {
			t.Errorf("patch wrote %d bytes, want %d (err=%v)", out.Len(), size, err)
		}
	})
}

func TestPROBE16VCDIFFOverflowFreeLengthAndZeroAllocEncode(t *testing.T) {
	// 1. Concrete uint64 wraparound witness:
	// hdrBytes=21 + dLenU=(2^63-1) + iLenU=(2^63-1) + aLenU=13 = 2^64 + 32 ≡ 32 == deltaLen.
	// Must return errDamagedPatch cleanly without slice-bounds panic.
	var winBody bytes.Buffer
	winBody.WriteByte(0)                           // tgtLen = 0 (1B)
	winBody.WriteByte(0)                           // deltaInd = 0 (1B)
	winBody.Write(appendVCDInt(nil, (1<<63)-1))    // dLenU = 2^63-1 (9B)
	winBody.Write(appendVCDInt(nil, (1<<63)-1))    // iLenU = 2^63-1 (9B)
	winBody.Write(appendVCDInt(nil, 13))           // aLenU = 13 (1B) -> hdrBytes = 21
	winBody.Write(make([]byte, 11))                // pad total deltaLen to 32
	if winBody.Len() != 32 {
		t.Fatalf("unexpected witness body len = %d", winBody.Len())
	}
	var patch bytes.Buffer
	patch.Write(vcdiffMagic[:])
	patch.WriteByte(0)                                      // hdrInd
	patch.WriteByte(0)                                      // winInd = 0
	patch.Write(appendVCDInt(nil, uint64(winBody.Len())))   // deltaLen = 32
	patch.Write(winBody.Bytes())

	var out bytes.Buffer
	if err := DecodeVCDIFF(&out, 0, bytes.NewReader(nil), 0, bytes.NewReader(patch.Bytes())); err == nil {
		t.Fatal("expected error for uint64-wraparound crafted VCDIFF window")
	}

	// 2. Multi-window RFC 3284 VCD_TARGET window still works when subsequent windows remain.
	var multi bytes.Buffer
	multi.Write(vcdiffMagic[:])
	multi.WriteByte(0)
	// Window 1: ADD "abcd" (4 bytes), no source.
	var w1 bytes.Buffer
	w1.Write(appendVCDInt(nil, 4)) // tgtLen
	w1.WriteByte(0)                // deltaInd
	w1.Write(appendVCDInt(nil, 4)) // dataLen
	w1.Write(appendVCDInt(nil, 1)) // instLen
	w1.Write(appendVCDInt(nil, 0)) // addrLen
	w1.WriteString("abcd")
	w1.WriteByte(vcdSingleADD[4])
	multi.WriteByte(0) // winInd = 0
	multi.Write(appendVCDInt(nil, uint64(w1.Len())))
	multi.Write(w1.Bytes())
	// Window 2: VCD_TARGET copying "abcd" from targetHist[0:4].
	var w2 bytes.Buffer
	w2.Write(appendVCDInt(nil, 4)) // tgtLen
	w2.WriteByte(0)                // deltaInd
	w2.Write(appendVCDInt(nil, 0)) // dataLen
	w2.Write(appendVCDInt(nil, 1)) // instLen
	w2.Write(appendVCDInt(nil, 1)) // addrLen
	w2.WriteByte(vcdSingleCOPY[0][4])
	w2.Write(appendVCDInt(nil, 0))
	multi.WriteByte(vcdTarget)
	multi.Write(appendVCDInt(nil, 4)) // srcSegLen
	multi.Write(appendVCDInt(nil, 0)) // srcSegPos
	multi.Write(appendVCDInt(nil, uint64(w2.Len())))
	multi.Write(w2.Bytes())

	out.Reset()
	if err := DecodeVCDIFF(&out, 8, bytes.NewReader(nil), 0, bytes.NewReader(multi.Bytes())); err != nil {
		t.Fatalf("multi-window VCD_TARGET decode failed: %v", err)
	}
	if out.String() != "abcdabcd" {
		t.Fatalf("multi-window VCD_TARGET output = %q, want abcdabcd", out.String())
	}

	// 3. vcdAddrCache.encode must perform 0 heap allocations.
	var cache vcdAddrCache
	cache.reset()
	allocs := testing.AllocsPerRun(1000, func() {
		_, _, _ = cache.encode(12345, 54321)
	})
	if allocs != 0 {
		t.Fatalf("vcdAddrCache.encode allocs/op = %.1f, want 0", allocs)
	}
}
