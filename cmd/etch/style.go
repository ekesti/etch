package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

func stylerFor(w io.Writer, cmd *cobra.Command) term.Styler {
	f := cmd.Root().PersistentFlags().Lookup("no-color")
	return term.NewStyler(w, f != nil && f.Value.String() == "true")
}

func warningPrinter(cmd *cobra.Command) func(string) {
	w := cmd.ErrOrStderr()
	st := stylerFor(w, cmd)
	return func(msg string) { fmt.Fprintln(w, st.Accent("Warning:"), msg) }
}

func result(cmd *cobra.Command, title string, details ...string) {
	w := cmd.OutOrStdout()
	st := stylerFor(w, cmd)
	fmt.Fprintln(w, term.Line(term.Columns(w), "  ", "      ", "  ", append([]string{st.Title(title)}, details...)...))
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

type helpRow struct{ label, desc string }

func renderHelp(w io.Writer, cmd *cobra.Command, fullHelp bool) {
	st := stylerFor(w, cmd)
	cols := term.Columns(w)
	section := func(title string) { fmt.Fprintf(w, "\n  %s\n", st.Bold(strings.ToUpper(title))) }
	rows := func(title string, entries []helpRow, width int) {
		if len(entries) == 0 {
			return
		}
		section(title)
		for _, r := range entries {
			width = max(width, term.Width(r.label))
		}
		for _, r := range entries {
			prefix := "    " + term.Pad(r.label, width) + "  "
			indent := strings.Repeat(" ", width+6)
			if cols-len(indent) < 24 {
				fmt.Fprintln(w, "    "+r.label)
				prefix, indent = "      ", "      "
			}
			fmt.Fprintln(w, term.Line(cols, prefix, indent, " ", strings.Fields(r.desc)...))
		}
	}
	if fullHelp {
		title := st.Title(displayCommandPath(cmd))
		if !cmd.HasParent() && cmd.Version != "" {
			title += st.Dim(term.TruncateEnd(" v"+cmd.Version, cols-2-term.Width(title)))
		}
		fmt.Fprintln(w, "  "+title)
		desc := cmd.Long
		if desc == "" {
			desc = cmd.Short
		}
		for line := range strings.Lines(strings.TrimSpace(desc)) {
			line = strings.TrimSuffix(line, "\n")
			if line == "" {
				fmt.Fprintln(w)
				continue
			}
			if term.Width(line)+6 > cols {
				line = term.Line(cols, "      ", "      ", " ", strings.Fields(line)...)
			} else {
				line = "      " + line
			}
			fmt.Fprintln(w, st.Dim(line))
		}
	}

	section("Usage")
	usage := displayUseLine(cmd)
	if cmd.HasAvailableSubCommands() {
		usage = displayCommandPath(cmd) + " <command>"
		if cmd.HasAvailableFlags() {
			usage += " [flags]"
		}
	}
	if term.Width(usage)+4 > cols {
		usage = strings.ReplaceAll(usage, "|", " | ")
	}
	fmt.Fprintln(w, term.Line(cols, "    ", "      ", " ", strings.Fields(usage)...))
	if len(cmd.Aliases) > 0 {
		section("Aliases")
		fmt.Fprintln(w, "    "+strings.Join(append([]string{cmd.Name()}, cmd.Aliases...), ", "))
	}

	if cmd.HasAvailableSubCommands() {
		groups := make(map[string][]helpRow)
		width := 0
		for _, c := range cmd.Commands() {
			if c.IsAvailableCommand() || c.Name() == "help" {
				width = max(width, term.Width(c.Name()))
				groups[c.GroupID] = append(groups[c.GroupID], helpRow{st.Accent(c.Name()), c.Short})
			}
		}
		for _, g := range cmd.Groups() {
			rows(g.Title, groups[g.ID], width)
		}
		label := "Commands"
		if len(cmd.Groups()) > 0 {
			label = "Additional commands"
		}
		rows(label, groups[""], width)
	} else if cmd.HasParent() && cmd.Parent().Name() == "ctl" {
		// These verbs are parsed by the control protocol, not Cobra.
		spec, _ := ctl.LookupSpec(cmd.Name())
		var verbs []helpRow
		for _, sub := range spec.Subcommands {
			verbs = append(verbs, helpRow{st.Accent(sub.Name), sub.Summary})
		}
		rows("Subcommands", verbs, 0)
	}
	if fullHelp && cmd.Example != "" {
		section("Examples")
		for line := range strings.Lines(strings.TrimSpace(cmd.Example)) {
			line = strings.TrimSpace(line)
			switch {
			case line == "":
				fmt.Fprintln(w)
			case strings.HasPrefix(line, "$ "):
				cmdLine := rewriteExampleCommand(line[2:], cliDisplayPrefix())
				fmt.Fprintln(w, term.Line(cols, "    "+st.Accent("$")+" ", "      ", " ", strings.Fields(cmdLine)...))
			default:
				fmt.Fprintln(w, st.Dim(term.Line(cols, "    ", "      ", " ", strings.Fields(line)...)))
			}
		}
	}
	flags := func(fs *pflag.FlagSet) []helpRow {
		var entries []helpRow
		fs.VisitAll(func(f *pflag.Flag) {
			if f.Hidden {
				return
			}
			label := "--" + f.Name
			if f.Shorthand != "" {
				label = "-" + f.Shorthand + ", " + label
			}
			label = st.Accent(label)
			if ft := f.Value.Type(); ft != "bool" {
				if ft == "stringSlice" {
					ft = "string…"
				}
				label += st.Dim(" <" + ft + ">")
			}
			usage := f.Usage
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "[]" && f.DefValue != "default" {
				usage += " " + st.Dim("(default "+f.DefValue+")")
			}
			entries = append(entries, helpRow{label, usage})
		})
		return entries
	}
	rows("Flags", flags(cmd.LocalFlags()), 0)
	rows("Global flags", flags(cmd.InheritedFlags()), 0)
	if fullHelp && cmd.HasAvailableSubCommands() {
		fmt.Fprintln(w, "\n"+st.Dim(term.Line(cols, "  ", "  ", " ", "Run '"+displayCommandPath(cmd), "<command> --help'", "for details.")))
	}
}

func renderCLIError(w io.Writer, root, target *cobra.Command, err error, noColor bool) {
	st := term.NewStyler(w, noColor)
	if target == nil {
		target = root
	}
	if ee, ok := err.(*exitError); ok && ee.printed {
		return
	}
	msg, _, _ := strings.Cut(err.Error(), "\n\nDid you mean this?")
	if rest, ok := strings.CutPrefix(msg, `unknown command "`); ok {
		if unknown, _, found := strings.Cut(rest, `"`); found {
			if names := target.SuggestionsFor(unknown); len(names) > 0 {
				fields := []string{st.Failure("Unknown command") + fmt.Sprintf(" %q.", unknown)}
				for i, name := range names {
					prefix := "or "
					if i == 0 {
						prefix = " Try "
					}
					fields = append(fields, prefix+st.Bold(displayCommandPath(target)+" "+name))
				}
				fmt.Fprintln(w, term.Line(term.Columns(w)-1, "  ", "   ", " ", fields...)+".")
				return
			}
		}
	}
	fmt.Fprintln(w, st.Failure("Error:"), msg)
	if ee, ok := err.(*exitError); !ok || ee.code == 2 {
		fmt.Fprintln(w, st.Dim("Run '"+displayCommandPath(target)+" --help' for usage."))
	}
}
