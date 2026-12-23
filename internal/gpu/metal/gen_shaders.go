//go:build ignore

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func cleanMetalEnv() []string {
	// Strip Nix/SDK overrides so macOS system MetalToolchain cryptexd lookup works under direnv.
	var cleanEnv []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DEVELOPER_DIR=") || strings.HasPrefix(kv, "SDKROOT=") {
			continue
		}
		cleanEnv = append(cleanEnv, kv)
	}
	return cleanEnv
}

func xcrunCommand(args ...string) *exec.Cmd {
	bin := "xcrun"
	if _, err := os.Stat("/usr/bin/xcrun"); err == nil {
		bin = "/usr/bin/xcrun"
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = cleanMetalEnv()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd
}

func findCryptexMetalBin() string {
	matches, _ := filepath.Glob("/var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-*/Metal.xctoolchain/usr/bin")
	for _, dir := range matches {
		if _, err := os.Stat(filepath.Join(dir, "metal")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "metallib")); err == nil {
				return dir
			}
		}
	}
	return ""
}

func runMetalTool(tool string, args ...string) error {
	if dir := findCryptexMetalBin(); dir != "" {
		cmd := exec.Command(filepath.Join(dir, tool), args...)
		cmd.Env = cleanMetalEnv()
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return xcrunCommand(append([]string{"-sdk", "macosx", tool}, args...)...).Run()
}

func must(err error, msg string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", msg, err)
		os.Exit(1)
	}
}
func main() {
	src, err := os.ReadFile("shaders.metal")
	must(err, "read shaders.metal")
	airPath := "shaders.air"
	defer os.Remove(airPath)
	must(runMetalTool("metal", "-c", "-O2", "-std=metal3.0", "-mmacosx-version-min=13.0", "shaders.metal", "-o", airPath), "metal compile failed")
	must(runMetalTool("metallib", airPath, "-o", "shaders.metallib"), "metallib link failed")
	sum := sha256.Sum256(src)
	must(os.WriteFile("shaders.sha256", []byte(hex.EncodeToString(sum[:])+"\n"), 0644), "write shaders.sha256")
}
