package pkgcmd

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/signcmd"
)

const finderHasCustomIcon = 0x0400

// DMGOptions configures macOS .dmg disk image packaging.
type DMGOptions struct {
	AppPath      string
	OutPath      string
	VolumeName   string
	SignIdentity string
	Notarize     bool
	NotaryOpts   signcmd.NotarizeOptions
	Warn         func(string)
}

var dmgFilesystems = []string{"HFS+", "APFS"}

// BuildDMG creates a compressed, Applications-linked macOS disk image from AppPath.
func BuildDMG(opts DMGOptions) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("building a macOS .dmg requires macOS (hdiutil)")
	}
	if strings.TrimSpace(opts.AppPath) == "" {
		return "", errors.New("BuildDMG expected a non-empty .app bundle path")
	}
	opts.AppPath = filepath.Clean(strings.TrimSpace(opts.AppPath))
	if strings.TrimSpace(opts.OutPath) != "" {
		opts.OutPath = filepath.Clean(strings.TrimSpace(opts.OutPath))
	}
	info, err := os.Stat(opts.AppPath)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !strings.HasSuffix(strings.ToLower(opts.AppPath), ".app") {
		return "", fmt.Errorf("BuildDMG expected a .app bundle directory, got %q", opts.AppPath)
	}
	appName := filepath.Base(opts.AppPath)
	volName := strings.TrimSpace(opts.VolumeName)
	if volName == "" {
		volName = strings.TrimSuffix(appName, filepath.Ext(appName))
	}
	outPath := opts.OutPath
	if outPath == "" {
		outPath = filepath.Join(filepath.Dir(opts.AppPath), strings.TrimSuffix(appName, ".app")+".dmg")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}

	if opts.Notarize {
		na := opts.NotaryOpts
		na.Artifact = opts.AppPath
		if err := signcmd.Notarize(na); err != nil {
			return "", err
		}
	}

	work, err := os.MkdirTemp(filepath.Dir(outPath), ".dmg-work-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	src := filepath.Join(work, "src")
	if err := os.Mkdir(src, 0o755); err != nil {
		return "", err
	}
	if err := runCommand("ditto", "--noclone", opts.AppPath, filepath.Join(src, appName)); err != nil {
		return "", err
	}
	if err := os.Symlink("/Applications", filepath.Join(src, "Applications")); err != nil {
		return "", err
	}
	if err := WriteDMGDSStore(filepath.Join(src, ".DS_Store"), appName); err != nil {
		return "", err
	}

	var hasIcon bool
	for _, iconCand := range []string{"AppIcon.icns"} {
		icnsPath := filepath.Join(opts.AppPath, "Contents", "Resources", iconCand)
		if _, serr := os.Stat(icnsPath); serr == nil {
			if err := copyFile(icnsPath, filepath.Join(src, ".VolumeIcon.icns"), 0o644); err != nil {
				return "", err
			}
			hasIcon = true
			break
		}
	}
	if !hasIcon {
		resEntries, _ := os.ReadDir(filepath.Join(opts.AppPath, "Contents", "Resources"))
		for _, e := range resEntries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".icns") {
				if err := copyFile(filepath.Join(opts.AppPath, "Contents", "Resources", e.Name()), filepath.Join(src, ".VolumeIcon.icns"), 0o644); err != nil {
					return "", err
				}
				hasIcon = true
				break
			}
		}
	}

	rw := filepath.Join(work, "rw.dmg")
	if err := createWritableDMG(volName, src, rw); err != nil {
		return "", err
	}

	mnt := filepath.Join(work, "mnt")
	if err := os.Mkdir(mnt, 0o755); err != nil {
		return "", err
	}
	disk, err := hdiutilAttach("-readwrite", "-noverify", "-noautoopen", "-nobrowse", "-mountpoint", mnt, rw)
	if err != nil {
		return "", err
	}
	attached := true
	defer func() {
		if attached {
			_ = exec.Command("hdiutil", "detach", "-force", disk).Run()
		}
	}()
	if hasIcon {
		if err := setFinderFlags(mnt, finderHasCustomIcon); err != nil {
			return "", err
		}
	}
	_ = os.RemoveAll(filepath.Join(mnt, ".fseventsd"))
	_ = os.RemoveAll(filepath.Join(mnt, ".Trashes"))
	if err := hdiutilRetrying("detach", disk); err != nil {
		return "", err
	}
	attached = false

	tmpDMG := filepath.Join(work, filepath.Base(outPath))
	if err := convertDMG(rw, tmpDMG); err != nil {
		return "", err
	}
	_ = os.Remove(outPath)
	if err := os.Rename(tmpDMG, outPath); err != nil {
		return "", err
	}

	if opts.SignIdentity != "" && opts.SignIdentity != "-" {
		if err := signcmd.Sign(signcmd.Options{
			Artifact: outPath,
			Identity: opts.SignIdentity,
			NoVerify: true,
			Warn:     opts.Warn,
		}); err != nil {
			return "", err
		}
	}
	if opts.Notarize {
		na := opts.NotaryOpts
		na.Artifact = outPath
		if err := signcmd.Notarize(na); err != nil {
			return "", err
		}
	}
	return outPath, nil
}

func convertDMG(rw, dmg string) error {
	if exec.Command("diskutil", "image", "create", "from", "-h").Run() == nil {
		return runCommand("diskutil", "image", "create", "from", "--format", "ULMO", rw, dmg)
	}
	return runCommand("hdiutil", "convert", rw, "-format", "ULMO", "-ov", "-o", dmg)
}

func createWritableDMG(volume, src, out string) error {
	var errs []error
	for _, fsType := range dmgFilesystems {
		args := []string{"create", "-ov", "-volname", volume, "-srcfolder", src, "-fs", fsType}
		if fsType == "HFS+" {
			args = append(args, "-fsargs", "-c c=64,a=16,e=16")
		}
		args = append(args, "-format", "UDRW", out)
		err := hdiutilRetrying(args...)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("on %s: %w", fsType, err))
		if isHdiutilBusy(err) {
			break
		}
	}
	return errors.Join(errs...)
}

func hdiutilAttach(args ...string) (string, error) {
	cmd := exec.Command("hdiutil", append([]string{"attach"}, args...)...)
	var errOut strings.Builder
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("hdiutil attach: %w\n%s", err, strings.TrimSpace(errOut.String()))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(f[0], "/dev/disk") {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("hdiutil attach did not report a device:\n%s", strings.TrimSpace(string(out)))
}

func hdiutilRetrying(args ...string) error {
	var first, err error
	for i := range 5 {
		if err = runCommand("hdiutil", args...); err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
		if !isHdiutilBusy(err) {
			break
		}
		if i < 4 {
			time.Sleep(time.Duration(2<<i) * time.Second)
		}
	}
	if err != first && first != nil {
		return fmt.Errorf("%w (first attempt: %v)", err, first)
	}
	return err
}

func isHdiutilBusy(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Resource busy")
}

func setFinderFlags(path string, flags uint16) error {
	var info [32]byte
	info[8], info[9] = byte(flags>>8), byte(flags)
	return runCommand("/usr/bin/xattr", "-wx", "com.apple.FinderInfo", hex.EncodeToString(info[:]), path)
}

func runCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
