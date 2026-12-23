// Package iconcmd compiles and resolves application icons across macOS
// (Assets.car from Icon Composer .icon via actool, plus .icns), Windows
// (.ico), and Linux (.png/.svg), with content-addressed local caching.
package iconcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
)

const (
	appleBundleIconName = "AppIcon"
	appleCatalogName    = "Assets.car"
)

var (
	icnsEntries = []struct {
		kind string
		size int
	}{
		{"ic11", 32},
		{"ic12", 64},
		{"ic07", 128},
		{"ic13", 256},
		{"ic08", 256},
		{"ic14", 512},
		{"ic09", 512},
		{"ic10", 1024},
	}
	windowsIconSizes = []int{16, 24, 32, 48, 64, 128, 256}
	pngMagic         = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
)

// ResolveOptions configures cross-platform icon resolution.
type ResolveOptions struct {
	TargetOS         string
	Icon             string
	MacOSIcon        string
	MinSystemVersion string
	CacheDir         string
	Warn             func(string)
}

// Resolved holds compiled/converted icon payloads for a target OS.
type Resolved struct {
	AssetsCar []byte
	ICNS      []byte
	IconName  string // "AppIcon" when AssetsCar supplies AppIcon
	ICNSName  string // filename inside Contents/Resources (default "AppIcon.icns")
	ICO       []byte
	PNG       []byte
	SVG       []byte
}

// Run dispatches `etch icon`.
func Run(args []string) int {
	fs := flag.NewFlagSet("icon", flag.ContinueOnError)
	inPath := fs.String("in", "", "input icon (.icon directory, .png, .svg, .icns, .ico, or .car)")
	basePNG := fs.String("png", "", "optional square PNG source for Windows/Linux fallbacks")
	outDir := fs.String("out", "dist/icons", "output directory for compiled icons")
	formats := fs.String("format", "", "comma-separated formats: car,icns,ico,png (default all applicable)")
	minMacOS := fs.String("min-macos", "", "minimum macOS deployment target for actool (default 13.0)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, err := appconfig.Load(".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
		return 1
	}

	src := cleanPath(strings.TrimSpace(*inPath))
	fallbackPNG := cleanPath(strings.TrimSpace(*basePNG))
	macOSIcon := ""
	if src == "" {
		if cfg.MacOS.Icon != "" {
			macOSIcon = cleanPath(cfg.ResolvePath(cfg.MacOS.Icon))
		}
		if cfg.Icon != "" {
			src = cleanPath(cfg.ResolvePath(cfg.Icon))
		} else if macOSIcon != "" {
			src = macOSIcon
		}
	} else {
		ext := strings.ToLower(filepath.Ext(src))
		if ext == ".icon" || ext == ".car" || ext == ".icns" {
			macOSIcon = src
		}
		if fallbackPNG != "" {
			src = fallbackPNG
		}
	}
	if src == "" && macOSIcon == "" {
		fmt.Fprintln(os.Stderr, "etch icon: no input icon specified (pass --in or set icon/macos.icon in etch.json)")
		return 2
	}

	minVer := strings.TrimSpace(*minMacOS)
	if minVer == "" {
		minVer = cfg.MacOS.MinVersion
	}
	if minVer == "" {
		minVer = "13.0"
	}

	want := map[string]bool{"car": true, "icns": true, "ico": true, "png": true}
	if strings.TrimSpace(*formats) != "" {
		want = make(map[string]bool)
		for _, f := range strings.Split(*formats, ",") {
			f = strings.TrimSpace(strings.ToLower(f))
			if f != "" {
				want[f] = true
			}
		}
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
		return 1
	}

	var written []string
	warn := func(msg string) {
		fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	}

	if want["car"] || want["icns"] {
		r, rerr := Resolve(ResolveOptions{
			TargetOS:         "darwin",
			Icon:             src,
			MacOSIcon:        macOSIcon,
			MinSystemVersion: minVer,
			Warn:             warn,
		})
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "etch icon (darwin): %v\n", rerr)
			return 1
		}
		if want["car"] && len(r.AssetsCar) > 0 {
			p := filepath.Join(*outDir, appleCatalogName)
			if err := os.WriteFile(p, r.AssetsCar, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
				return 1
			}
			written = append(written, p)
		}
		if want["icns"] && len(r.ICNS) > 0 {
			name := r.ICNSName
			if name == "" {
				name = appleBundleIconName + ".icns"
			}
			p := filepath.Join(*outDir, name)
			if err := os.WriteFile(p, r.ICNS, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
				return 1
			}
			written = append(written, p)
		}
	}

	if want["ico"] {
		r, rerr := Resolve(ResolveOptions{
			TargetOS:         "windows",
			Icon:             src,
			MacOSIcon:        macOSIcon,
			MinSystemVersion: minVer,
			Warn:             warn,
		})
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "etch icon (windows): %v\n", rerr)
			return 1
		}
		if len(r.ICO) > 0 {
			p := filepath.Join(*outDir, "AppIcon.ico")
			if err := os.WriteFile(p, r.ICO, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
				return 1
			}
			written = append(written, p)
		}
	}

	if want["png"] {
		r, rerr := Resolve(ResolveOptions{
			TargetOS:         "linux",
			Icon:             src,
			MacOSIcon:        macOSIcon,
			MinSystemVersion: minVer,
			Warn:             warn,
		})
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "etch icon (png): %v\n", rerr)
			return 1
		}
		if len(r.PNG) > 0 {
			p := filepath.Join(*outDir, "icon.png")
			if err := os.WriteFile(p, r.PNG, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
				return 1
			}
			written = append(written, p)
		}
		if len(r.SVG) > 0 {
			p := filepath.Join(*outDir, "icon.svg")
			if err := os.WriteFile(p, r.SVG, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "etch icon: %v\n", err)
				return 1
			}
			written = append(written, p)
		}
	}

	if len(written) == 0 {
		fmt.Fprintln(os.Stderr, "etch icon: no outputs matched the requested formats")
		return 1
	}
	for _, p := range written {
		fmt.Printf("wrote %s\n", p)
	}
	return 0
}

// Resolve resolves and converts configured icons for opts.TargetOS.
func Resolve(opts ResolveOptions) (*Resolved, error) {
	opts.Icon = cleanPath(opts.Icon)
	opts.MacOSIcon = cleanPath(opts.MacOSIcon)
	if opts.CacheDir == "" {
		if base, err := os.UserCacheDir(); err == nil && base != "" {
			opts.CacheDir = filepath.Join(base, "etch", "icons")
		}
	}
	if opts.MinSystemVersion == "" {
		opts.MinSystemVersion = "13.0"
	}
	warn := opts.Warn
	if warn == nil {
		warn = func(string) {}
	}

	out := &Resolved{}
	switch opts.TargetOS {
	case "darwin":
		if opts.MacOSIcon != "" {
			ext := strings.ToLower(filepath.Ext(opts.MacOSIcon))
			switch ext {
			case ".icon":
				info, err := os.Stat(opts.MacOSIcon)
				if err != nil {
					return nil, err
				}
				if !info.IsDir() {
					return nil, fmt.Errorf("macos.icon %q is not an Icon Composer .icon directory", opts.MacOSIcon)
				}
				if runtime.GOOS == "darwin" {
					car, icns, cerr := CompileAppleIcon(opts.MacOSIcon, opts.MinSystemVersion, opts.CacheDir)
					if cerr == nil {
						out.AssetsCar = car
						out.ICNS = icns
						out.IconName = appleBundleIconName
						out.ICNSName = appleBundleIconName + ".icns"
						return out, nil
					}
					warn(fmt.Sprintf("skipping %s (%v); falling back to PNG icon if present", filepath.Base(opts.MacOSIcon), cerr))
				} else {
					warn(fmt.Sprintf("skipping %s: compiling .icon requires macOS with Xcode actool", filepath.Base(opts.MacOSIcon)))
				}
			case ".car":
				data, err := os.ReadFile(opts.MacOSIcon)
				if err != nil {
					return nil, err
				}
				out.AssetsCar = data
				out.IconName = appleBundleIconName
			case ".icns":
				data, err := os.ReadFile(opts.MacOSIcon)
				if err != nil {
					return nil, err
				}
				out.ICNS = data
				out.ICNSName = filepath.Base(opts.MacOSIcon)
				return out, nil
			case ".png":
				icns, err := cachedConvert(opts.CacheDir, "icns", opts.MacOSIcon, PNGToICNS)
				if err != nil {
					return nil, err
				}
				out.ICNS = icns
				out.ICNSName = appleBundleIconName + ".icns"
				return out, nil
			}
		}
		if opts.Icon != "" {
			ext := strings.ToLower(filepath.Ext(opts.Icon))
			switch ext {
			case ".icns":
				data, err := os.ReadFile(opts.Icon)
				if err != nil {
					return nil, err
				}
				out.ICNS = data
				out.ICNSName = filepath.Base(opts.Icon)
			case ".png":
				icns, err := cachedConvert(opts.CacheDir, "icns", opts.Icon, PNGToICNS)
				if err != nil {
					return nil, err
				}
				out.ICNS = icns
				out.ICNSName = appleBundleIconName + ".icns"
			case ".icon":
				if runtime.GOOS == "darwin" {
					car, icns, cerr := CompileAppleIcon(opts.Icon, opts.MinSystemVersion, opts.CacheDir)
					if cerr != nil {
						return nil, cerr
					}
					out.AssetsCar = car
					out.ICNS = icns
					out.IconName = appleBundleIconName
					out.ICNSName = appleBundleIconName + ".icns"
				}
			}
		}
		return out, nil

	case "windows":
		if opts.Icon != "" {
			ext := strings.ToLower(filepath.Ext(opts.Icon))
			switch ext {
			case ".ico":
				data, err := os.ReadFile(opts.Icon)
				if err != nil {
					return nil, err
				}
				out.ICO = data
				return out, nil
			case ".png":
				ico, err := cachedConvert(opts.CacheDir, "ico", opts.Icon, PNGToICO)
				if err != nil {
					return nil, err
				}
				out.ICO = ico
				return out, nil
			}
		}
		iconSrc := firstNonEmpty(opts.MacOSIcon, opts.Icon)
		if strings.EqualFold(filepath.Ext(iconSrc), ".icon") && runtime.GOOS == "darwin" {
			if _, icns, err := CompileAppleIcon(iconSrc, opts.MinSystemVersion, opts.CacheDir); err == nil {
				if pngBytes, perr := ExtractPNGFromICNS(icns); perr == nil {
					ico, ierr := PNGToICO(pngBytes)
					if ierr != nil {
						return nil, ierr
					}
					out.ICO = ico
					return out, nil
				}
			}
		}
		return out, nil

	case "linux":
		if opts.Icon != "" {
			ext := strings.ToLower(filepath.Ext(opts.Icon))
			switch ext {
			case ".svg":
				data, err := os.ReadFile(opts.Icon)
				if err != nil {
					return nil, err
				}
				out.SVG = data
				return out, nil
			case ".png":
				data, err := os.ReadFile(opts.Icon)
				if err != nil {
					return nil, err
				}
				if err := ValidatePNG(data); err != nil {
					return nil, err
				}
				out.PNG = data
				return out, nil
			}
		}
		iconSrc := firstNonEmpty(opts.MacOSIcon, opts.Icon)
		if strings.EqualFold(filepath.Ext(iconSrc), ".icon") && runtime.GOOS == "darwin" {
			if _, icns, err := CompileAppleIcon(iconSrc, opts.MinSystemVersion, opts.CacheDir); err == nil {
				if pngBytes, perr := ExtractPNGFromICNS(icns); perr == nil {
					out.PNG = pngBytes
					return out, nil
				}
			}
		}
		return out, nil

	default:
		return nil, fmt.Errorf("unsupported target OS %q for icon resolution", opts.TargetOS)
	}
}

// ValidatePNG verifies that src is a readable square PNG image.
func ValidatePNG(src []byte) error {
	cfg, err := png.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return fmt.Errorf("icon must be a PNG: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width != cfg.Height {
		return fmt.Errorf("icon must be square, got %dx%d", cfg.Width, cfg.Height)
	}
	return nil
}

// PNGToICNS renders standard macOS .icns icon entries with PNG payloads
// (omitting legacy icp4/icp5 which macOS IconServices misreads as ARGB).
func PNGToICNS(src []byte) ([]byte, error) {
	if err := ValidatePNG(src); err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	for _, e := range icnsEntries {
		var p bytes.Buffer
		if err := png.Encode(&p, ResizeSquare(img, e.size)); err != nil {
			return nil, err
		}
		body.WriteString(e.kind)
		_ = binary.Write(&body, binary.BigEndian, uint32(p.Len()+8))
		body.Write(p.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(body.Len()+8))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// PNGToICO renders a multi-resolution Windows .ico file with PNG payloads.
func PNGToICO(src []byte) ([]byte, error) {
	if err := ValidatePNG(src); err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	payloads := make([][]byte, len(windowsIconSizes))
	for i, sz := range windowsIconSizes {
		var p bytes.Buffer
		if err := png.Encode(&p, ResizeSquare(img, sz)); err != nil {
			return nil, err
		}
		payloads[i] = p.Bytes()
	}
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(windowsIconSizes))})
	offset := 6 + 16*len(windowsIconSizes)
	for i, sz := range windowsIconSizes {
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		out.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
		_ = binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(payloads[i])), uint32(offset)})
		offset += len(payloads[i])
	}
	for _, p := range payloads {
		out.Write(p)
	}
	return out.Bytes(), nil
}

// ExtractPNGFromICNS extracts the highest-resolution embedded PNG payload from icns.
func ExtractPNGFromICNS(icns []byte) ([]byte, error) {
	if len(icns) < 8 || string(icns[:4]) != "icns" {
		return nil, fmt.Errorf("invalid icns header")
	}
	totalLen := int(binary.BigEndian.Uint32(icns[4:8]))
	if totalLen > len(icns) {
		totalLen = len(icns)
	}
	var best []byte
	bestW := 0
	for pos := 8; pos+8 <= totalLen; {
		chunkLen := int(binary.BigEndian.Uint32(icns[pos+4 : pos+8]))
		if chunkLen < 8 || pos+chunkLen > totalLen {
			break
		}
		payload := icns[pos+8 : pos+chunkLen]
		if bytes.HasPrefix(payload, pngMagic) {
			if cfg, err := png.DecodeConfig(bytes.NewReader(payload)); err == nil {
				if cfg.Width > bestW {
					bestW = cfg.Width
					best = append([]byte(nil), payload...)
				}
			}
		}
		pos += chunkLen
	}
	if len(best) == 0 {
		return nil, fmt.Errorf("no PNG payload found inside icns")
	}
	return best, nil
}

// CompileAppleIcon compiles an Icon Composer .icon directory into Assets.car
// and AppIcon.icns via xcrun actool, caching results by content hash.
func CompileAppleIcon(iconDir, minSystemVersion, cacheDir string) (car []byte, icns []byte, err error) {
	if runtime.GOOS != "darwin" {
		return nil, nil, fmt.Errorf("actool requires macOS")
	}
	if minSystemVersion == "" {
		minSystemVersion = "13.0"
	}
	info, err := os.Stat(iconDir)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%q is not a .icon directory", iconDir)
	}

	actoolPath, err := exec.LookPath("xcrun")
	if err != nil {
		return nil, nil, fmt.Errorf("xcrun not found: %w", err)
	}
	_ = actoolPath

	cacheKey, kerr := appleIconCacheKey(iconDir, minSystemVersion)
	if kerr == nil && cacheDir != "" {
		carP := filepath.Join(cacheDir, cacheKey, appleCatalogName)
		icnsP := filepath.Join(cacheDir, cacheKey, appleBundleIconName+".icns")
		carB, e1 := os.ReadFile(carP)
		icnsB, e2 := os.ReadFile(icnsP)
		if e1 == nil && e2 == nil && len(carB) > 0 && len(icnsB) > 0 {
			return carB, icnsB, nil
		}
	}

	tmp, err := os.MkdirTemp("", "etch-actool-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)

	stagedIcon := filepath.Join(tmp, appleBundleIconName+".icon")
	if err := os.CopyFS(stagedIcon, os.DirFS(iconDir)); err != nil {
		return nil, nil, err
	}
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, nil, err
	}
	cmd := exec.Command("xcrun", "actool", stagedIcon,
		"--compile", outDir,
		"--output-format", "human-readable-text",
		"--platform", "macosx",
		"--target-device", "mac",
		"--minimum-deployment-target", minSystemVersion,
		"--app-icon", appleBundleIconName,
		"--output-partial-info-plist", filepath.Join(outDir, "partial.plist"),
	)
	msg, cmdErr := cmd.CombinedOutput()
	carData, carErr := os.ReadFile(filepath.Join(outDir, appleCatalogName))
	icnsData, icnsErr := os.ReadFile(filepath.Join(outDir, appleBundleIconName+".icns"))
	if cmdErr != nil || carErr != nil || icnsErr != nil {
		return nil, nil, fmt.Errorf("actool failed: %v\n%s", firstErr(cmdErr, carErr, icnsErr), strings.TrimSpace(string(msg)))
	}

	if kerr == nil && cacheDir != "" {
		targetDir := filepath.Join(cacheDir, cacheKey)
		if mkErr := os.MkdirAll(targetDir, 0o755); mkErr == nil {
			_ = writeFileAtomic(filepath.Join(targetDir, appleCatalogName), carData)
			_ = writeFileAtomic(filepath.Join(targetDir, appleBundleIconName+".icns"), icnsData)
		}
	}
	return carData, icnsData, nil
}

func appleIconCacheKey(iconDir, minVer string) (string, error) {
	var files []string
	err := filepath.WalkDir(iconDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		files = append(files, p)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)

	h := sha256.New()
	_, _ = io.WriteString(h, "min="+minVer+"\n")
	for _, p := range files {
		rel, _ := filepath.Rel(iconDir, p)
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, filepath.ToSlash(rel)+"\x00")
		h.Write(data)
		h.Write([]byte{0})
	}
	return "actool-" + hex.EncodeToString(h.Sum(nil)[:16]), nil
}

func cachedConvert(cacheDir, kind, srcPath string, fn func([]byte) ([]byte, error)) ([]byte, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(src)
	key := kind + "-" + hex.EncodeToString(sum[:16]) + "." + kind
	if cacheDir != "" {
		if data, err := os.ReadFile(filepath.Join(cacheDir, key)); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	out, err := fn(src)
	if err != nil {
		return nil, fmt.Errorf("icon %s: %w", srcPath, err)
	}
	if cacheDir != "" && os.MkdirAll(cacheDir, 0o755) == nil {
		_ = writeFileAtomic(filepath.Join(cacheDir, key), out)
	}
	return out, nil
}

func writeFileAtomic(dst string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, dst)
}

// ResizeSquare scales img to size x size using premultiplied area averaging
// when downscaling and bilinear filtering when upscaling.
func ResizeSquare(img image.Image, size int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if w <= 0 || h <= 0 || size <= 0 {
		return dst
	}
	sx, sy := float64(w)/float64(size), float64(h)/float64(size)
	at := func(x, y int) (float64, float64, float64, float64) {
		cx := b.Min.X + min(max(x, 0), w-1)
		cy := b.Min.Y + min(max(y, 0), h-1)
		c := color.NRGBAModel.Convert(img.At(cx, cy)).(color.NRGBA)
		a := float64(c.A)
		return float64(c.R) * a, float64(c.G) * a, float64(c.B) * a, a
	}
	for y := range size {
		for x := range size {
			var r, g, bl, a, n float64
			if sx >= 1 {
				x0 := int(float64(x) * sx)
				x1 := max(int(float64(x+1)*sx), x0+1)
				y0 := int(float64(y) * sy)
				y1 := max(int(float64(y+1)*sy), y0+1)
				for yy := y0; yy < y1; yy++ {
					for xx := x0; xx < x1; xx++ {
						cr, cg, cb, ca := at(xx, yy)
						r, g, bl, a, n = r+cr, g+cg, bl+cb, a+ca, n+1
					}
				}
			} else {
				fx, fy := (float64(x)+0.5)*sx-0.5, (float64(y)+0.5)*sy-0.5
				x0, y0 := int(math.Floor(fx)), int(math.Floor(fy))
				dx, dy := fx-float64(x0), fy-float64(y0)
				for _, s := range [4]struct {
					x, y int
					wt   float64
				}{
					{x0, y0, (1 - dx) * (1 - dy)},
					{x0 + 1, y0, dx * (1 - dy)},
					{x0, y0 + 1, (1 - dx) * dy},
					{x0 + 1, y0 + 1, dx * dy},
				} {
					cr, cg, cb, ca := at(s.x, s.y)
					r, g, bl, a, n = r+cr*s.wt, g+cg*s.wt, bl+cb*s.wt, a+ca*s.wt, n+s.wt
				}
			}
			if a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(max(0, min(int(r/a+0.5), 255))),
				G: uint8(max(0, min(int(g/a+0.5), 255))),
				B: uint8(max(0, min(int(bl/a+0.5), 255))),
				A: uint8(max(0, min(int(a/n+0.5), 255))),
			})
		}
	}
	return dst
}

func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
