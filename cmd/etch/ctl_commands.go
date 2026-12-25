package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"ekesti.dev/etch/cmd/etch/internal/ctlcmd"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func newCtlCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "ctl",
		GroupID:                    "dev",
		Short:                      "Inspect and control a running Etch dev/probe session",
		Long:                       "Connects to a running Etch app over its DevTools control socket. Protocol subcommands are generated directly from ctl.CommandCatalog().",
		SuggestionsMinimumDistance: 2,
		RunE:                       requireSubcommandRunE,
		Example: strings.TrimSpace(`
  $ etch ctl status
  $ etch ctl tree --filter "Settings" --depth 6
  $ etch ctl windows resize 1024 720
  $ etch ctl i18n locale zh-Hans
  $ etch ctl screenshot --out frame.png
`),
	}

	pf := cmd.PersistentFlags()
	pf.String("addr", "", "control socket/address (auto-discovered if omitted)")
	pf.Bool("json", false, "emit raw JSON output")
	pf.Duration("timeout", 0, "control dial/command timeout")

	cmd.AddGroup(
		&cobra.Group{ID: "session", Title: "Session & Server"},
		&cobra.Group{ID: "ui", Title: "UI Inspection"},
		&cobra.Group{ID: "input", Title: "Interactive Input & Trace"},
		&cobra.Group{ID: "audit", Title: "Audits"},
		&cobra.Group{ID: "perf", Title: "Performance & Telemetry"},
		&cobra.Group{ID: "capture", Title: "Capture & Automation"},
		&cobra.Group{ID: "env", Title: "Environment & Overrides"},
		&cobra.Group{ID: "util", Title: "Utilities"},
	)

	for _, spec := range ctl.CommandCatalog() {
		cmd.AddCommand(newCtlSpecCmd(spec))
	}

	cmd.AddCommand(
		newCtlSessionsCmd(),
		newCtlRawCmd(),
	)

	// Hidden top-level shortcuts supported by ctlcmd for muscle memory.
	for _, shortcut := range []string{"click", "rclick", "dblclick", "hover", "move", "type", "key", "scroll", "drag", "when"} {
		sc := shortcut
		cmd.AddCommand(&cobra.Command{
			Use:                sc,
			Hidden:             true,
			DisableFlagParsing: true,
			RunE: func(c *cobra.Command, args []string) error {
				fwd := forwardCtlPersistentFlags(c)
				fwd = append(fwd, sc)
				fwd = append(fwd, args...)
				return runSubprocessExit(ctlcmd.RunIO(fwd, c.InOrStdin(), c.OutOrStdout(), c.ErrOrStderr()))
			},
		})
	}

	return cmd
}

func newCtlSpecCmd(spec ctl.CommandSpec) *cobra.Command {
	use := spec.Name
	if spec.Usage != "" {
		use += " " + spec.Usage
	}

	var longBuf strings.Builder
	longBuf.WriteString(spec.Summary)
	if len(spec.Subcommands) > 0 {
		longBuf.WriteString("\n\nSubcommands:")
		maxLen := 0
		for _, sub := range spec.Subcommands {
			if len(sub.Name) > maxLen {
				maxLen = len(sub.Name)
			}
		}
		for _, sub := range spec.Subcommands {
			pad := strings.Repeat(" ", maxLen-len(sub.Name)+2)
			fmt.Fprintf(&longBuf, "\n  %s%s%s", sub.Name, pad, sub.Summary)
		}
	}

	subCmd := &cobra.Command{
		Use:               use,
		Aliases:           spec.Aliases,
		GroupID:           spec.Group,
		Short:             spec.Summary,
		Long:              longBuf.String(),
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: completeCtlVerbArgs(spec),
		RunE: func(c *cobra.Command, args []string) error {
			fwd := forwardCtlPersistentFlags(c)
			fwd = append(fwd, spec.Name)
			fwd = append(fwd, args...)
			fwd = append(fwd, forwardChangedFlags(c, ctlSpecForwardFlags(spec.Flags)...)...)
			return runSubprocessExit(ctlcmd.RunIO(fwd, c.InOrStdin(), c.OutOrStdout(), c.ErrOrStderr()))
		},
	}

	bindCtlSpecFlags(subCmd, spec.Flags)
	switch spec.Name {
	case ctl.CmdInput, ctl.CmdRule, ctl.CmdPixel, "pick", "windows":
		// Stop pflag parsing at the first positional argument so sub-verb flags
		// (e.g. `rule add --on ... --wait 3s`, `input click --test-id ...`) and
		// negative numeric deltas/coordinates (`input scroll 400 420 0 -30`,
		// `pixel 10 -20`) pass verbatim to ctlcmd without disabling Cobra's
		// own flag parsing for persistent flags and `__complete`.
		subCmd.Flags().SetInterspersed(false)
	}
	return subCmd
}

var ctlSpecFlagAliases = map[string][]string{
	"flat":    {"no-interactive"},
	"do":      {"step"},
	"spec":    {"json-spec"},
	"node":    {"node-id", "node_id"},
	"crop-px": {"crop_px"},
}

func ctlSpecForwardFlags(names []string) []string {
	out := make([]string, 0, len(names)+6)
	for _, name := range names {
		out = append(out, name)
		out = append(out, ctlSpecFlagAliases[name]...)
	}
	return out
}

func bindCtlSpecFlags(cmd *cobra.Command, names []string) {
	f := cmd.Flags()
	if slices.Contains(names, "filter") {
		f.String("filter", "", "filter tree nodes by substring")
	}
	if slices.Contains(names, "depth") {
		f.Int("depth", -1, "max UI tree depth (-1 = auto)")
	}
	if slices.Contains(names, "max-children") {
		f.Int("max-children", -1, "max children per node in tree output")
	}
	if slices.Contains(names, "interactive") {
		f.BoolP("interactive", "i", false, "open interactive tree navigator")
	}
	if slices.Contains(names, "flat") {
		f.Bool("flat", false, "print tree without hierarchy indentation")
		f.Bool("no-interactive", false, "alias for --flat")
		_ = f.MarkHidden("no-interactive")
	}
	if slices.Contains(names, "out") {
		f.StringP("out", "o", "", "output file path")
		_ = cmd.RegisterFlagCompletionFunc("out", extCompletions("png", "json"))
	}
	if slices.Contains(names, "since") {
		f.String("since", "", "return records after this sequence/second watermark")
	}
	if slices.Contains(names, "limit") {
		f.Int("limit", 20, "max items returned by list commands")
	}
	if slices.Contains(names, "gc") {
		f.Bool("gc", false, "run runtime.GC() before snapshotting memory")
	}
	if slices.Contains(names, "node") {
		f.Uint64("node", 0, "capture bounds of a specific UI node ID")
		f.Uint64("node-id", 0, "alias for --node")
		f.Uint64("node_id", 0, "alias for --node")
		_ = f.MarkHidden("node-id")
		_ = f.MarkHidden("node_id")
	}
	if slices.Contains(names, "pad") {
		f.Float32("pad", 0, "padding in DIPs around captured node bounds")
	}
	if slices.Contains(names, "crop") {
		f.String("crop", "", "crop rectangle in DIPs (x,y,w,h)")
	}
	if slices.Contains(names, "crop-px") {
		f.String("crop-px", "", "crop rectangle in physical pixels (x,y,w,h)")
		f.String("crop_px", "", "alias for --crop-px")
		_ = f.MarkHidden("crop_px")
	}
	if slices.Contains(names, "backend") {
		f.String("backend", "", "renderer backend override (auto, metal, vulkan, software)")
		_ = cmd.RegisterFlagCompletionFunc("backend", fixedCompletions("auto", "metal", "vulkan", "software"))
	}
	if slices.Contains(names, "scale") {
		f.Float32("scale", 0, "render scale factor override")
	}
	if slices.Contains(names, "inline") {
		f.Bool("inline", false, "return PNG bytes base64-encoded inline in JSON response")
	}
	if slices.Contains(names, "file") {
		f.StringP("file", "f", "", "read JSON spec from file")
		_ = cmd.RegisterFlagCompletionFunc("file", extCompletions("json"))
	}
	if slices.Contains(names, "spec") {
		f.String("spec", "", "inline JSON spec payload")
		f.String("json-spec", "", "alias for --spec")
		_ = f.MarkHidden("json-spec")
	}
	if slices.Contains(names, "continue-on-error") {
		f.Bool("continue-on-error", false, "continue executing remaining steps after an error")
	}
	if slices.Contains(names, "var") {
		f.StringArray("var", nil, "template variable assignment (key=value, repeatable)")
	}
	if slices.Contains(names, "do") {
		f.StringArray("do", nil, "command step to execute (repeatable)")
		f.StringArray("step", nil, "alias for --do")
		_ = f.MarkHidden("step")
	}
	if slices.Contains(names, "on") {
		f.String("on", "", "trigger predicate expression (e.g. frame.jank)")
	}
	if slices.Contains(names, "event") {
		f.String("event", "", "explicit rule event kind (frame, input, scope, poll)")
		_ = cmd.RegisterFlagCompletionFunc("event", fixedCompletions("frame", "input", "scope", "poll"))
	}
	if slices.Contains(names, "poll-cmd") {
		f.String("poll-cmd", "", "command to run on each poll interval")
	}
	if slices.Contains(names, "poll") {
		f.String("poll", "", "poll interval duration (e.g. 250ms)")
	}
	if slices.Contains(names, "id") {
		f.String("id", "", "explicit rule identifier")
	}
	if slices.Contains(names, "name") {
		f.String("name", "", "human-readable rule name")
	}
	if slices.Contains(names, "post-frames") {
		f.Int("post-frames", 0, "frames to wait after match before firing actions")
	}
	if slices.Contains(names, "debounce") {
		f.Int("debounce", 0, "consecutive matching frames required before firing")
	}
	if slices.Contains(names, "cooldown") {
		f.String("cooldown", "", "minimum duration between rule fires (e.g. 5s)")
	}
	if slices.Contains(names, "cooldown-frames") {
		f.Int("cooldown-frames", 0, "minimum frames between rule fires")
	}
	if slices.Contains(names, "once") {
		f.Bool("once", false, "auto-disable rule after firing once (max_fires=1)")
	}
	if slices.Contains(names, "max-fires") {
		f.Int("max-fires", 0, "auto-disable rule after N fires (0 = unlimited)")
	}
	if slices.Contains(names, "include-cold") {
		f.Bool("include-cold", false, "allow rule to match cold-resume frames")
	}
	if slices.Contains(names, "disabled") {
		f.Bool("disabled", false, "register rule initially disabled")
	}
	if slices.Contains(names, "wait") {
		f.String("wait", "", "block until the newly added rule fires (optional timeout, e.g. 5s)")
	}
}

func newCtlSessionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "sessions",
		GroupID: "util",
		Short:   "List discovered active Etch dev/probe sessions",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			fwd := forwardCtlPersistentFlags(c)
			fwd = append(fwd, "sessions")
			return runSubprocessExit(ctlcmd.RunIO(fwd, c.InOrStdin(), c.OutOrStdout(), c.ErrOrStderr()))
		},
	}
}

func newCtlRawCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "raw <command> [args...]",
		GroupID:           "util",
		Short:             "Send raw protocol command and arguments verbatim",
		ValidArgsFunction: completeCtlRawArgs,
		RunE: func(c *cobra.Command, args []string) error {
			fwd := forwardCtlPersistentFlags(c)
			fwd = append(fwd, "raw")
			fwd = append(fwd, args...)
			return runSubprocessExit(ctlcmd.RunIO(fwd, c.InOrStdin(), c.OutOrStdout(), c.ErrOrStderr()))
		},
	}
	// Stop flag parsing at the first positional <command> so flags belonging
	// to the raw protocol command itself are preserved verbatim while still
	// honoring ctl's persistent --addr/--json/--timeout flags before it.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

func forwardCtlPersistentFlags(cmd *cobra.Command) []string {
	var out []string
	// Persistent flags live on parent `ctl` (inherited flags).
	for _, name := range []string{"addr", "json", "timeout"} {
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
		out = append(out, "--"+name, f.Value.String())
	}
	if f := cmd.Root().PersistentFlags().Lookup("no-color"); f != nil && f.Changed && f.Value.String() == "true" {
		out = append(out, "--no-color")
	}
	return out
}
