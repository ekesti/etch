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

var shaderJobs = []struct{ src, out, def string }{
	{"cull.comp", "cs_cull.spv", "-DENTRY_CULL"},
	{"cull.comp", "cs_cull_spans.spv", "-DENTRY_CULL_SPANS"},
	{"cull.comp", "cs_cull_scatter.spv", "-DENTRY_CULL_SCATTER"},
	{"earlyz.vert", "earlyz.vert.spv", ""}, {"earlyz.frag", "earlyz.frag.spv", ""},
	{"unified.vert", "unified.vert.spv", ""}, {"unified.frag", "unified.frag.spv", ""},
	{"unified.frag", "unified_subpixel.frag.spv", "-DDUAL_SRC_SUBPIXEL"},
	{"backdrop.frag", "backdrop.frag.spv", ""},
	{"backdrop_tbdr.frag", "backdrop_tbdr2.frag.spv", "-DTBDR_ATTS=2"},
	{"backdrop_tbdr.frag", "backdrop_tbdr3.frag.spv", "-DTBDR_ATTS=3"},
	{"backdrop_tbdr.frag", "backdrop_tbdr5.frag.spv", "-DTBDR_ATTS=5"},
	{"layer.vert", "layer.vert.spv", ""}, {"layer.frag", "layer.frag.spv", ""},
	{"layer_push.frag", "layer_push.frag.spv", ""},
	{"layer_tbdr.frag", "layer_tbdr2.frag.spv", "-DTBDR_ATTS=2"},
	{"layer_tbdr.frag", "layer_tbdr3.frag.spv", "-DTBDR_ATTS=3"},
	{"layer_tbdr.frag", "layer_tbdr5.frag.spv", "-DTBDR_ATTS=5"},
	{"blur.comp", "blur.comp.spv", ""}, {"custom.vert", "custom.vert.spv", ""},
}

func main() {
	glslc, err := exec.LookPath("glslc")
	if err != nil {
		fmt.Fprintf(os.Stderr, "glslc not found in PATH: %v\n", err)
		os.Exit(1)
	}
	var digests []string
	for _, j := range shaderJobs {
		inPath, outPath := filepath.Join("shaders", j.src), filepath.Join("shaders", j.out)
		args := []string{"--target-env=vulkan1.3", "--target-spv=spv1.6", "-O", "-Ishaders"}
		if j.def != "" {
			args = append(args, j.def)
		}
		if out, err := exec.Command(glslc, append(args, inPath, "-o", outPath)...).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "glslc %s (%s) failed: %v\n%s\n", j.src, j.out, err, out)
			os.Exit(1)
		}
		spv, err := os.ReadFile(outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", outPath, err)
			os.Exit(1)
		}
		sum := sha256.Sum256(spv)
		digests = append(digests, fmt.Sprintf("%s  %s", hex.EncodeToString(sum[:]), j.out))
	}
	if err := os.WriteFile("shaders.sha256", []byte(strings.Join(digests, "\n")+"\n"), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write shaders.sha256: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("compiled %d SPIR-V 1.6 shaders with %s\n", len(shaderJobs), glslc)
}
