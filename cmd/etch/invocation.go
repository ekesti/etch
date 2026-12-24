package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// invokedViaGoTool reports whether arg0 looks like an executable launched by
// `go tool etch` (or `go run`), which executes out of Go's build/tool cache.
func invokedViaGoTool(arg0 string) bool {
	if override := strings.TrimSpace(os.Getenv("ETCH_CLI_INVOCATION")); override != "" {
		return strings.Contains(override, "go tool")
	}
	if arg0 == "" {
		return false
	}
	norm := strings.ReplaceAll(filepath.ToSlash(arg0), "\\", "/")
	if cache := strings.TrimSpace(os.Getenv("GOCACHE")); cache != "" {
		cacheNorm := strings.TrimRight(strings.ReplaceAll(filepath.ToSlash(cache), "\\", "/"), "/")
		if cacheNorm != "" && strings.HasPrefix(norm, cacheNorm+"/") {
			return true
		}
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "go-build" || (strings.HasPrefix(seg, "go-build") && len(seg) > len("go-build")) {
			return true
		}
	}
	return false
}

func cliDisplayPrefix() string {
	if override := strings.TrimSpace(os.Getenv("ETCH_CLI_INVOCATION")); override != "" {
		return override
	}
	if len(os.Args) > 0 && invokedViaGoTool(os.Args[0]) {
		return "go tool etch"
	}
	return "etch"
}

func displayCommandPath(cmd *cobra.Command) string {
	return replaceRootName(cmd.CommandPath(), cliDisplayPrefix())
}

func displayUseLine(cmd *cobra.Command) string {
	return replaceRootName(cmd.UseLine(), cliDisplayPrefix())
}

func replaceRootName(s, prefix string) string {
	if prefix == "" || prefix == "etch" {
		return s
	}
	if s == "etch" {
		return prefix
	}
	if strings.HasPrefix(s, "etch ") {
		return prefix + s[len("etch"):]
	}
	return s
}

func rewriteExampleCommand(cmdLine, prefix string) string {
	if prefix == "" || prefix == "etch" {
		return cmdLine
	}
	if cmdLine == "etch" || strings.HasPrefix(cmdLine, "etch ") {
		return prefix + cmdLine[len("etch"):]
	}
	// Handle examples with leading env assignments, e.g. `ETCH_FOO=bar etch notarize ...`.
	if idx := strings.Index(cmdLine, " etch "); idx >= 0 {
		return cmdLine[:idx+1] + prefix + cmdLine[idx+1+len("etch"):]
	}
	return cmdLine
}
