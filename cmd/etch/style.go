package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"ekesti.dev/etch/cmd/etch/internal/term"
)

func stylerFor(w io.Writer, cmd *cobra.Command) term.Styler {
	noColor := false
	if cmd != nil {
		if f := cmd.Root().PersistentFlags().Lookup("no-color"); f != nil && f.Value != nil {
			noColor = f.Value.String() == "true"
		}
	}
	return term.NewStyler(w, noColor)
}

func installStyledHelp(root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		renderHelp(cmd.OutOrStdout(), cmd, true)
	})
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		renderHelp(cmd.OutOrStderr(), cmd, false)
		return nil
	})
}

func renderHelp(w io.Writer, cmd *cobra.Command, fullHelp bool) {
	st := stylerFor(w, cmd)

	if fullHelp {
		title := st.BoldCyan(displayCommandPath(cmd))
		if !cmd.HasParent() && cmd.Version != "" {
			title += " " + st.Dim("v"+cmd.Version)
		}
		fmt.Fprintln(w, title)
		desc := strings.TrimSpace(cmd.Long)
		if desc == "" {
			desc = strings.TrimSpace(cmd.Short)
		}
		if desc != "" {
			fmt.Fprintf(w, "%s\n", st.Dim(desc))
		}
		fmt.Fprintln(w)
	}

	// Usage
	fmt.Fprintln(w, st.Bold("Usage"))
	if cmd.Runnable() && !cmd.HasAvailableSubCommands() {
		fmt.Fprintf(w, "  %s\n", displayUseLine(cmd))
	}
	if cmd.HasAvailableSubCommands() {
		line := displayCommandPath(cmd) + " " + st.Cyan("<command>")
		if cmd.HasAvailableFlags() {
			line += " " + st.Dim("[flags]")
		}
		fmt.Fprintf(w, "  %s\n", line)
	}
	if len(cmd.Aliases) > 0 {
		fmt.Fprintf(w, "\n%s\n  %s\n", st.Bold("Aliases"), st.Dim(strings.Join(append([]string{cmd.Name()}, cmd.Aliases...), ", ")))
	}

	// Subcommands (grouped then ungrouped)
	if cmd.HasAvailableSubCommands() {
		cmds := cmd.Commands()
		grouped := make(map[string]bool)
		for _, g := range cmd.Groups() {
			var entries []cmdRow
			for _, c := range cmds {
				if c.GroupID == g.ID && c.IsAvailableCommand() {
					entries = append(entries, cmdRow{name: c.Name(), desc: c.Short})
					grouped[c.Name()] = true
				}
			}
			if len(entries) > 0 {
				renderCommandSection(w, st, g.Title, entries)
			}
		}
		var ungrouped []cmdRow
		for _, c := range cmds {
			if !grouped[c.Name()] && (c.IsAvailableCommand() || c.Name() == "help") {
				ungrouped = append(ungrouped, cmdRow{name: c.Name(), desc: c.Short})
			}
		}
		if len(ungrouped) > 0 {
			header := "Commands"
			if len(cmd.Groups()) > 0 {
				header = "Other"
			}
			renderCommandSection(w, st, header, ungrouped)
		}
	}

	// Flags & Global Flags
	localRows := collectFlagRows(cmd.LocalFlags())
	if len(localRows) > 0 {
		renderFlagSection(w, st, "Flags", localRows)
	}
	inheritedRows := collectFlagRows(cmd.InheritedFlags())
	if len(inheritedRows) > 0 {
		renderFlagSection(w, st, "Global Flags", inheritedRows)
	}

	// Examples
	prefix := cliDisplayPrefix()
	if fullHelp && strings.TrimSpace(cmd.Example) != "" {
		fmt.Fprintf(w, "\n%s\n", st.Bold("Examples"))
		for _, line := range strings.Split(strings.TrimRight(cmd.Example, "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "":
				fmt.Fprintln(w)
			case strings.HasPrefix(trimmed, "$ "):
				cmdLine := rewriteExampleCommand(strings.TrimPrefix(trimmed, "$ "), prefix)
				fmt.Fprintf(w, "  %s %s\n", st.Dim("$"), cmdLine)
			case strings.HasPrefix(trimmed, "#"):
				fmt.Fprintf(w, "  %s\n", st.Dim(trimmed))
			default:
				fmt.Fprintf(w, "  %s\n", st.Dim(trimmed))
			}
		}
	}

	if fullHelp && cmd.HasAvailableSubCommands() {
		fmt.Fprintf(w, "\n%s\n", st.Dim(fmt.Sprintf("Run '%s <command> --help' for details.", displayCommandPath(cmd))))
	}
}

type cmdRow struct {
	name string
	desc string
}

func renderCommandSection(w io.Writer, st term.Styler, header string, rows []cmdRow) {
	maxW := 0
	for _, r := range rows {
		if len(r.name) > maxW {
			maxW = len(r.name)
		}
	}
	maxW = max(maxW, 11)
	fmt.Fprintf(w, "\n%s\n", st.Bold(header))
	for _, r := range rows {
		pad := strings.Repeat(" ", maxW-len(r.name)+2)
		fmt.Fprintf(w, "  %s%s%s\n", st.Cyan(r.name), pad, st.Dim(r.desc))
	}
}

type flagRow struct {
	label   string
	typeStr string
	usage   string
	defVal  string
}

func collectFlagRows(fs *pflag.FlagSet) []flagRow {
	var rows []flagRow
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		var label string
		if f.Shorthand != "" {
			label = fmt.Sprintf("-%s, --%s", f.Shorthand, f.Name)
		} else {
			label = fmt.Sprintf("    --%s", f.Name)
		}
		typeStr := ""
		if ft := f.Value.Type(); ft != "bool" {
			typeStr = "<" + ft + ">"
		}
		def := ""
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "[]" {
			def = f.DefValue
		}
		rows = append(rows, flagRow{
			label:   label,
			typeStr: typeStr,
			usage:   f.Usage,
			defVal:  def,
		})
	})
	return rows
}

func renderFlagSection(w io.Writer, st term.Styler, header string, rows []flagRow) {
	maxW := 0
	for _, r := range rows {
		lw := len(r.label)
		if r.typeStr != "" {
			lw += 1 + len(r.typeStr)
		}
		if lw > maxW {
			maxW = lw
		}
	}
	fmt.Fprintf(w, "\n%s\n", st.Bold(header))
	for _, r := range rows {
		sig := r.label
		visLen := len(r.label)
		if r.typeStr != "" {
			sig += " " + st.Dim(r.typeStr)
			visLen += 1 + len(r.typeStr)
		}
		pad := strings.Repeat(" ", maxW-visLen+2)
		line := st.Dim(r.usage)
		if r.defVal != "" {
			line += " " + st.Dim("("+r.defVal+")")
		}
		fmt.Fprintf(w, "  %s%s%s\n", sig, pad, line)
	}
}

func renderCLIError(w io.Writer, root, target *cobra.Command, err error, noColor bool) {
	st := term.NewStyler(w, noColor)
	if ee, ok := err.(*exitError); ok {
		if ee.printed {
			return
		}
		fmt.Fprintf(w, "%s %s\n", st.BoldRed("error:"), ee.msg)
		if target != nil {
			fmt.Fprintf(w, "%s\n", st.Dim(fmt.Sprintf("Run '%s --help' for usage.", displayCommandPath(target))))
		}
		return
	}

	msg := err.Error()
	if before, _, hasCobraSugg := strings.Cut(msg, "\n\nDid you mean this?"); hasCobraSugg {
		msg = strings.TrimSpace(before)
	}
	fmt.Fprintf(w, "%s %s\n", st.BoldRed("error:"), msg)

	// Extract unknown command name and surface Cobra's typo suggestions cleanly.
	cmd := target
	if cmd == nil {
		cmd = root
	}
	if strings.HasPrefix(msg, `unknown command "`) {
		rest := strings.TrimPrefix(msg, `unknown command "`)
		if unknown, _, ok := strings.Cut(rest, `"`); ok && unknown != "" {
			if sugg := cmd.SuggestionsFor(unknown); len(sugg) > 0 {
				fmt.Fprintf(w, "\n%s\n", st.Dim("Did you mean:"))
				for _, s := range sugg {
					fmt.Fprintf(w, "  %s\n", st.Cyan(s))
				}
			}
		}
	}
	fmt.Fprintf(w, "%s\n", st.Dim(fmt.Sprintf("Run '%s --help' for usage.", displayCommandPath(cmd))))
}
