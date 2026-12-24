package iconcmd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ekesti.dev/etch/cmd/etch/internal/clierr"
)

func makeSquarePNG(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			if (x+y)%2 == 0 {
				img.SetNRGBA(x, y, color.NRGBA{R: 32, G: 112, B: 224, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 240, G: 245, B: 255, A: 220})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPNGToICNSAndExtractPNG(t *testing.T) {
	t.Parallel()
	src := makeSquarePNG(t, 256)
	icns, err := PNGToICNS(src)
	if err != nil {
		t.Fatalf("PNGToICNS: %v", err)
	}
	if len(icns) < 8 || string(icns[:4]) != "icns" {
		t.Fatalf("missing icns header")
	}
	wantSizes := map[string]int{
		"ic11": 32, "ic12": 64, "ic07": 128, "ic13": 256, "ic08": 256,
		"ic14": 512, "ic09": 512, "ic10": 1024,
	}
	seen := make(map[string]int)
	total := int(binary.BigEndian.Uint32(icns[4:8]))
	if total != len(icns) {
		t.Fatalf("icns header len %d != actual %d", total, len(icns))
	}
	for pos := 8; pos+8 <= len(icns); {
		kind := string(icns[pos : pos+4])
		clen := int(binary.BigEndian.Uint32(icns[pos+4 : pos+8]))
		if kind == "icp4" || kind == "icp5" {
			t.Fatalf("legacy chunk %s must not be written", kind)
		}
		payload := icns[pos+8 : pos+clen]
		cfg, err := png.DecodeConfig(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("chunk %s invalid PNG: %v", kind, err)
		}
		seen[kind] = cfg.Width
		pos += clen
	}
	for k, w := range wantSizes {
		if seen[k] != w {
			t.Fatalf("chunk %s width=%d, want %d", k, seen[k], w)
		}
	}

	extracted, err := ExtractPNGFromICNS(icns)
	if err != nil {
		t.Fatalf("ExtractPNGFromICNS: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(extracted))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 1024 || cfg.Height != 1024 {
		t.Fatalf("extracted PNG size = %dx%d, want 1024x1024", cfg.Width, cfg.Height)
	}
}

func TestPNGToICO(t *testing.T) {
	t.Parallel()
	src := makeSquarePNG(t, 256)
	ico, err := PNGToICO(src)
	if err != nil {
		t.Fatalf("PNGToICO: %v", err)
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if count != len(windowsIconSizes) {
		t.Fatalf("ico entry count = %d, want %d", count, len(windowsIconSizes))
	}
	for i := range count {
		off := 6 + i*16
		size := binary.LittleEndian.Uint32(ico[off+8 : off+12])
		start := binary.LittleEndian.Uint32(ico[off+12 : off+16])
		payload := ico[start : start+size]
		cfg, err := png.DecodeConfig(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("ico entry %d invalid PNG: %v", i, err)
		}
		if cfg.Width != windowsIconSizes[i] {
			t.Fatalf("ico entry %d width=%d, want %d", i, cfg.Width, windowsIconSizes[i])
		}
	}
}

func TestValidateRejectsNonSquarePNG(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	if err := ValidatePNG(b.Bytes()); err == nil {
		t.Fatal("expected error for non-square PNG")
	}
}

func TestCompileMissingInput(t *testing.T) {
	t.Chdir(t.TempDir())
	_, err := Compile(Options{Out: "out"})
	if _, ok := errors.AsType[clierr.Usage](err); !ok {
		t.Fatalf("expected usage error for missing input, got %v", err)
	}
}

func TestCompileReturnsWrittenPathsAndWarnsAboutSkippedIcon(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "") // No xcrun, even on macOS.
	if err := os.Mkdir("Demo.icon", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("etch.json", []byte(`{"icon":"demo.svg","macos":{"icon":"Demo.icon"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	if err := os.WriteFile("demo.svg", svg, 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	paths, err := Compile(Options{
		Out:    "out",
		Format: "car,png",
		Warn:   func(msg string) { warnings = append(warnings, msg) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Demo.icon") {
		t.Fatalf("expected a warning about Demo.icon, got %q", warnings)
	}
	if len(paths) != 1 || paths[0] != filepath.Join("out", "icon.svg") {
		t.Fatalf("unexpected output paths: %q", paths)
	}
	if data, err := os.ReadFile(paths[0]); err != nil || !bytes.Equal(data, svg) {
		t.Fatalf("compiled SVG = %q, err = %v", data, err)
	}
}

func TestResolveCrossPlatformAndCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache")
	pngPath := filepath.Join(dir, "icon.png")
	if err := os.WriteFile(pngPath, makeSquarePNG(t, 128), 0o644); err != nil {
		t.Fatal(err)
	}

	mac, err := Resolve(ResolveOptions{TargetOS: "darwin", Icon: pngPath, CacheDir: cacheDir})
	if err != nil || len(mac.ICNS) == 0 {
		t.Fatalf("Resolve darwin failed: res=%+v err=%v", mac, err)
	}
	// Second run should hit cache cleanly.
	mac2, err := Resolve(ResolveOptions{TargetOS: "darwin", Icon: pngPath, CacheDir: cacheDir})
	if err != nil || !bytes.Equal(mac.ICNS, mac2.ICNS) {
		t.Fatalf("cached darwin resolve mismatch: err=%v", err)
	}

	win, err := Resolve(ResolveOptions{TargetOS: "windows", Icon: pngPath, CacheDir: cacheDir})
	if err != nil || len(win.ICO) == 0 {
		t.Fatalf("Resolve windows failed: res=%+v err=%v", win, err)
	}
	lin, err := Resolve(ResolveOptions{TargetOS: "linux", Icon: pngPath, CacheDir: cacheDir})
	if err != nil || len(lin.PNG) == 0 {
		t.Fatalf("Resolve linux failed: res=%+v err=%v", lin, err)
	}
}

func TestCompileAppleIconRejectsInvalidDir(t *testing.T) {
	t.Parallel()
	bad := filepath.Join(t.TempDir(), "file.icon")
	if err := os.WriteFile(bad, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CompileAppleIcon(bad, "13.0", ""); err == nil {
		t.Fatal("expected error for non-directory .icon path")
	}
}

func TestCLI13ResizeSquareUpscaleEdgeClamp(t *testing.T) {
	t.Parallel()
	// Dark border (0,0,0,255) next to bright interior (255,255,255,255) triggers negative fx/fy
	// on upscale; without math.Floor and >=0 clamp, border pixels wrap modulo 256 to bright glitches.
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			if x == 0 || y == 0 {
				src.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	dst := ResizeSquare(src, 32)
	corner := dst.NRGBAAt(0, 0)
	if corner.R != 0 || corner.G != 0 || corner.B != 0 || corner.A != 255 {
		t.Fatalf("upscaled (0,0) corner glitched to %+v, want {0,0,0,255}", corner)
	}
	edge := dst.NRGBAAt(0, 16)
	if edge.R != 0 || edge.G != 0 || edge.B != 0 || edge.A != 255 {
		t.Fatalf("upscaled (0,16) edge glitched to %+v, want {0,0,0,255}", edge)
	}
}
