package main

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/version"
)

type exitError struct {
	code    int
	msg     string
	printed bool
}

func (e *exitError) Error() string { return e.msg }

func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	var noColor bool

	root := &cobra.Command{
		Use:                        "etch",
		Short:                      "Pure-Go desktop UI, Metal/GPU runtime, and release toolchain",
		Version:                    version.Resolved(),
		SilenceErrors:              true,
		SilenceUsage:               true,
		SuggestionsMinimumDistance: 2,
		Example: strings.TrimSpace(`
  # Run app in dev mode with live Build-Before-Swap & i18n watch
  $ etch dev

  # Inspect or switch locale of a running dev app
  $ etch ctl i18n locale zh-Hans

  # Build, sign, and package a macOS bundle from etch.json
  $ etch build --bundle
  $ etch package --checksums dist/darwin-arm64/MyApp.app
`),
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetVersionTemplate("etch v{{.Version}}\n")
	root.PersistentFlags().BoolVar(&noColor, "no-color", false, "disable ANSI color output")

	root.AddGroup(
		&cobra.Group{ID: "dev", Title: "Development"},
		&cobra.Group{ID: "build", Title: "Build & Release"},
		&cobra.Group{ID: "tools", Title: "Tooling"},
	)

	root.AddCommand(
		newDevCmd(),
		newDevToolsCmd(),
		newCtlCmd(),
		newTraceCmd(),
		newBuildCmd(),
		newKeygenCmd(),
		newShadersCmd(),
		newIconCmd(),
		newSignCmd(),
		newNotarizeCmd(),
		newPackageCmd(),
		newI18nCmd(),
		newVersionCmd(),
		newCompletionCmd(root),
	)

	installStyledHelp(root)
	registerCompletions(root)
	return root
}

func executeCLI(args []string, stdout, stderr io.Writer) int {
	root := newRootCmd(stdout, stderr)
	root.SetArgs(normalizeSingleDashLongFlags(root, args))

	target, err := root.ExecuteC()
	if err == nil {
		return 0
	}

	noColor := hasNoColorArg(args)
	if ee, ok := err.(*exitError); ok {
		renderCLIError(stderr, root, target, ee, noColor)
		if ee.code != 0 {
			return ee.code
		}
		return 1
	}

	renderCLIError(stderr, root, target, err, noColor)
	return 2
}

func hasNoColorArg(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--no-color" || a == "-no-color" || a == "--no-color=true" {
			return true
		}
	}
	return false
}

// normalizeSingleDashLongFlags allows standard Go-style single-dash long flags
// (e.g. -platform, -version, -skip-notarize) alongside POSIX double-dash flags
// whenever the flag name exactly matches a registered long flag on the resolved
// command or its persistent ancestors.
//
// It also protects leading negative finite numeric coordinates on ctl
// subcommands (e.g. `etch ctl pixel -10 20`) from being parsed as unknown
// shorthand flags by inserting `--` before them.
func normalizeSingleDashLongFlags(root *cobra.Command, args []string) []string {
	if len(args) == 0 {
		return args
	}
	if args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd {
		return args
	}

	lookupLongFlag := func(cmd *cobra.Command, name string) *pflag.Flag {
		if name == "" {
			return nil
		}
		if f := cmd.Flags().Lookup(name); f != nil {
			return f
		}
		if f := cmd.PersistentFlags().Lookup(name); f != nil {
			return f
		}
		for p := cmd.Parent(); p != nil; p = p.Parent() {
			if f := p.PersistentFlags().Lookup(name); f != nil {
				return f
			}
		}
		return nil
	}
	lookupShortFlag := func(cmd *cobra.Command, short string) *pflag.Flag {
		if len(short) != 1 {
			return nil
		}
		if f := cmd.Flags().ShorthandLookup(short); f != nil {
			return f
		}
		if f := cmd.PersistentFlags().ShorthandLookup(short); f != nil {
			return f
		}
		for p := cmd.Parent(); p != nil; p = p.Parent() {
			if f := p.PersistentFlags().ShorthandLookup(short); f != nil {
				return f
			}
		}
		return nil
	}
	lookupFlag := func(cmd *cobra.Command, raw string) *pflag.Flag {
		if strings.HasPrefix(raw, "--") {
			name, _, _ := strings.Cut(raw[2:], "=")
			return lookupLongFlag(cmd, name)
		}
		if strings.HasPrefix(raw, "-") && len(raw) > 1 {
			name, _, _ := strings.Cut(raw[1:], "=")
			if len(name) == 1 {
				return lookupShortFlag(cmd, name)
			}
			return lookupLongFlag(cmd, name)
		}
		return nil
	}
	flagTakesArg := func(f *pflag.Flag) bool {
		return f != nil && f.Value != nil && f.Value.Type() != "bool" && f.NoOptDefVal == ""
	}

	// Pass 1: resolve the active subcommand chain while skipping values of
	// non-boolean flags so e.g. `etch ctl --addr /tmp/x tree -depth 3` resolves `tree`.
	cur := root
	subEnd := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if !strings.Contains(a, "=") {
				if f := lookupFlag(cur, a); flagTakesArg(f) {
					i++
				}
			}
			continue
		}
		if sub := findSub(cur, a); sub != nil {
			cur = sub
			subEnd = i + 1
			if cur.DisableFlagParsing {
				break
			}
			continue
		}
		break
	}

	hasLongFlag := func(name string) bool {
		if name == "help" || (cur == root && name == "version") {
			return true
		}
		return lookupLongFlag(cur, name) != nil
	}

	nonInterspersed := isNonInterspersedCtlCmd(cur)
	isCtlSub := cur.Parent() != nil && cur.Parent().Name() == "ctl" && cur.Name() != "raw" && !cur.DisableFlagParsing

	out := make([]string, 0, len(args)+1)
	seenPos := false
	insertedDash := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if i < subEnd {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 {
				rest := a[1:]
				name, _, hasEq := strings.Cut(rest, "=")
				if len(name) > 1 && hasLongFlag(name) {
					a = "--" + rest
				}
				out = append(out, a)
				if !hasEq {
					if f := lookupFlag(cur, a); flagTakesArg(f) && i+1 < len(args) {
						i++
						out = append(out, args[i])
					}
				}
				continue
			}
			out = append(out, a)
			if strings.HasPrefix(a, "-") && len(a) > 1 && !strings.Contains(a, "=") {
				if f := lookupFlag(cur, a); flagTakesArg(f) && i+1 < len(args) {
					i++
					out = append(out, args[i])
				}
			}
			continue
		}

		if cur.DisableFlagParsing || (nonInterspersed && seenPos) {
			out = append(out, args[i:]...)
			break
		}

		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if isCtlSub && !insertedDash && !seenPos && isNegativeFiniteNumber(a) {
				out = append(out, "--")
				out = append(out, args[i:]...)
				insertedDash = true
				break
			}
			if !strings.HasPrefix(a, "--") && len(a) > 2 {
				rest := a[1:]
				name, _, _ := strings.Cut(rest, "=")
				if len(name) > 1 && hasLongFlag(name) {
					a = "--" + rest
				}
			}
			out = append(out, a)
			if !strings.Contains(a, "=") {
				if f := lookupFlag(cur, a); flagTakesArg(f) && i+1 < len(args) {
					i++
					out = append(out, args[i])
				}
			}
			continue
		}

		seenPos = true
		out = append(out, a)
	}
	return out
}

func isNonInterspersedCtlCmd(cmd *cobra.Command) bool {
	if cmd == nil || cmd.Parent() == nil || cmd.Parent().Name() != "ctl" {
		return false
	}
	switch cmd.Name() {
	case "raw", ctl.CmdInput, ctl.CmdRule, ctl.CmdPixel, "pick", "windows":
		return true
	default:
		return false
	}
}

func isNegativeFiniteNumber(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	if (s[1] < '0' || s[1] > '9') && s[1] != '.' {
		return false
	}
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func forwardChangedFlags(cmd *cobra.Command, names ...string) []string {
	var out []string
	for _, name := range names {
		f := cmd.Flags().Lookup(name)
		if f == nil || !f.Changed {
			continue
		}
		if f.Value.Type() == "bool" {
			if f.Value.String() == "true" {
				out = append(out, "--"+name)
			} else {
				out = append(out, fmt.Sprintf("--%s=%s", name, f.Value.String()))
			}
			continue
		}
		if sv, ok := f.Value.(interface{ GetSlice() []string }); ok {
			for _, elem := range sv.GetSlice() {
				out = append(out, "--"+name, elem)
			}
			continue
		}
		out = append(out, "--"+name, f.Value.String())
	}
	return out
}

func runSubprocessExit(code int) error {
	if code == 0 {
		return nil
	}
	return &exitError{code: code, printed: true}
}

func requireSubcommandRunE(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
	}
	return cmd.Help()
}
