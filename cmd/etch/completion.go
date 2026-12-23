package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/ctlcmd"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func newCompletionCmd(root *cobra.Command) *cobra.Command {
	var noDesc bool
	cmd := &cobra.Command{
		Use:                   "completion [bash|zsh|fish|powershell]",
		GroupID:               "tools",
		Short:                 "Generate dynamic shell completion script (uses etch __complete)",
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		Long:                  "Generates shell autocompletion scripts powered by Etch's live __complete server (completing subcommands, flags, ctl protocol verbs, platforms, icons, and project locales from etch.json).",
		Example: strings.TrimSpace(`
  # With go tool etch (define a project-aware shell helper once):
  $ etch() { go tool etch "$@"; }

  # Zsh (current session):
  $ source <(go tool etch completion zsh)

  # Zsh (persistent):
  $ go tool etch completion zsh > "${fpath[1]}/_etch"

  # Bash:
  $ source <(go tool etch completion bash)

  # Fish:
  $ function etch; go tool etch $argv; end
  $ go tool etch completion fish | source

  # PowerShell:
  $ function etch { go tool etch @args }
  $ go tool etch completion powershell | Out-String | Invoke-Expression
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletionV2(out, !noDesc)
			case "zsh":
				if noDesc {
					return root.GenZshCompletionNoDesc(out)
				}
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, !noDesc)
			case "powershell":
				if noDesc {
					return root.GenPowerShellCompletion(out)
				}
				return root.GenPowerShellCompletionWithDesc(out)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
	cmd.Flags().BoolVar(&noDesc, "no-descriptions", false, "disable completion descriptions")
	return cmd
}

func registerCompletions(root *cobra.Command) {
	if cmd := findSub(root, "dev"); cmd != nil {
		_ = cmd.RegisterFlagCompletionFunc("overlay", fixedCompletions(
			"off\tDisable overlays",
			"damage\tFlash dirty damage rects",
			"clips\tVisualize clip rects",
			"rebuilds\tHighlight scope rebuilds",
			"layout\tShow box layout bounds",
			"hits\tVisualize hit-test regions",
			"all\tEnable all overlays",
		))
		_ = cmd.RegisterFlagCompletionFunc("probe", fixedCompletions(
			"off\tDisable probe telemetry",
			"default\tStandard frame & event spans",
			"all\tFull verbose telemetry",
		))
	}

	if cmd := findSub(root, "build"); cmd != nil {
		_ = cmd.RegisterFlagCompletionFunc("platform", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeCSV(toComplete, []string{
				"darwin/arm64\tmacOS Apple Silicon",
				"darwin/amd64\tmacOS Intel",
				"darwin/universal\tmacOS Universal (arm64 + amd64)",
				"linux/amd64\tLinux x86_64",
				"linux/arm64\tLinux ARM64",
				"windows/amd64\tWindows x64",
				"windows/arm64\tWindows ARM64",
			})
		})
		_ = cmd.RegisterFlagCompletionFunc("sign", completeSigningIdentities)
		_ = cmd.RegisterFlagCompletionFunc("update-key", extCompletions("key"))
		_ = cmd.RegisterFlagCompletionFunc("icon", extCompletions("icon", "png", "svg", "icns", "ico"))
		_ = cmd.RegisterFlagCompletionFunc("config", extCompletions("json"))
	}

	if cmd := findSub(root, "icon"); cmd != nil {
		_ = cmd.RegisterFlagCompletionFunc("format", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeCSV(toComplete, []string{
				"car\tmacOS compiled Assets.car (Xcode actool)",
				"icns\tmacOS Apple Icon Image",
				"ico\tWindows multi-size icon",
				"png\tLinux PNG icon",
			})
		})
		_ = cmd.RegisterFlagCompletionFunc("in", extCompletions("icon", "png", "svg", "icns", "ico", "car"))
		_ = cmd.RegisterFlagCompletionFunc("png", extCompletions("png"))
	}

	if cmd := findSub(root, "package"); cmd != nil {
		_ = cmd.RegisterFlagCompletionFunc("format", func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completeCSV(toComplete, []string{
				"dmg\tmacOS compressed disk image",
				"tar.gz\tPortable Linux tarball",
				"deb\tDebian / Ubuntu .deb package",
				"rpm\tFedora / RHEL / openSUSE .rpm package",
				"zip\tCross-platform zip archive",
			})
		})
		_ = cmd.RegisterFlagCompletionFunc("arch", fixedCompletions("arm64", "amd64", "universal", "386"))
		_ = cmd.RegisterFlagCompletionFunc("config", extCompletions("json"))
		cmd.ValidArgsFunction = func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []string{"app", "AppDir", "exe"}, cobra.ShellCompDirectiveFilterFileExt
		}
	}

	if cmd := findSub(root, "sign"); cmd != nil {
		_ = cmd.RegisterFlagCompletionFunc("identity", completeSigningIdentities)
		_ = cmd.RegisterFlagCompletionFunc("config", extCompletions("json"))
		_ = cmd.RegisterFlagCompletionFunc("entitlements", extCompletions("plist"))
		_ = cmd.RegisterFlagCompletionFunc("cert", extCompletions("pfx", "p12"))
	}

	if cmd := findSub(root, "notarize"); cmd != nil {
		cmd.ValidArgsFunction = func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []string{"app", "dmg", "pkg", "zip"}, cobra.ShellCompDirectiveFilterFileExt
		}
	}

	if i18nCmd := findSub(root, "i18n"); i18nCmd != nil {
		for _, subName := range []string{"gen", "sync", "check", "extract"} {
			if sub := findSub(i18nCmd, subName); sub != nil {
				_ = sub.RegisterFlagCompletionFunc("source", completeProjectLocales(false))
			}
		}
	}
}

func completeCtlVerbArgs(spec ctl.CommandSpec) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		tokens := make([]string, 0, 1+len(args))
		tokens = append(tokens, spec.Name)
		tokens = append(tokens, args...)

		live := probeLiveCompletion(ctlFlagAddr(cmd), tokens, toComplete)

		var static []string
		if len(args) == 0 {
			for _, sub := range spec.Subcommands {
				static = append(static, sub.Name+"\t"+sub.Summary)
			}
		} else {
			subName := strings.ToLower(args[0])
			if (spec.Name == "i18n" || spec.Name == "env") && subName == "locale" && len(args) == 1 {
				static, _ = completeProjectLocales(true)(cmd, nil, toComplete)
			} else if len(args) == 1 {
				for _, sub := range spec.Subcommands {
					if strings.EqualFold(sub.Name, subName) {
						static = append(static, sub.Args...)
						break
					}
				}
			}
		}

		merged := mergeCompletions(live, filterPrefix(static, toComplete))
		return merged, cobra.ShellCompDirectiveNoFileComp
	}
}

func completeCtlRawArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	live := probeLiveCompletion(ctlFlagAddr(cmd), args, toComplete)

	var static []string
	if len(args) == 0 {
		specs := ctl.CommandCatalog()
		static = make([]string, 0, len(specs))
		for _, s := range specs {
			static = append(static, s.Name+"\t"+s.Summary)
		}
		static = filterPrefix(static, toComplete)
	} else if spec, ok := ctl.LookupSpec(args[0]); ok {
		return completeCtlVerbArgs(spec)(cmd, args[1:], toComplete)
	}

	return mergeCompletions(live, static), cobra.ShellCompDirectiveNoFileComp
}

func ctlFlagAddr(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	if f := cmd.Flags().Lookup("addr"); f != nil && f.Value != nil {
		return f.Value.String()
	}
	return ""
}

func probeLiveCompletion(flagAddr string, args []string, prefix string) []string {
	addr, err := ctlcmd.ResolveAddr(flagAddr)
	if err != nil || strings.TrimSpace(addr) == "" {
		return nil
	}
	cl, err := ctl.DialTimeout(addr, 50*time.Millisecond)
	if err != nil {
		return nil
	}
	defer cl.Close()
	cl.SetCommandTimeout(60 * time.Millisecond)

	res, err := cl.Complete(args, prefix)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(res.Items))
	for _, it := range res.Items {
		if it.Description != "" {
			out = append(out, it.Value+"\t"+it.Description)
		} else {
			out = append(out, it.Value)
		}
	}
	return out
}

func mergeCompletions(primary, fallback []string) []string {
	seen := make(map[string]bool, len(primary)+len(fallback))
	out := make([]string, 0, len(primary)+len(fallback))
	for _, list := range [][]string{primary, fallback} {
		for _, item := range list {
			val, _, _ := strings.Cut(item, "\t")
			if seen[val] {
				continue
			}
			seen[val] = true
			out = append(out, item)
		}
	}
	return out
}

func completeProjectLocales(includeDevSpecial bool) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		var items []string
		if cfg, err := appconfig.Load("."); err == nil {
			if cfg.I18n == nil {
				cfg.I18n = &appconfig.I18nConfig{Dir: "locales", Source: "en"}
			}
			if langs, lerr := cfg.DiscoverLanguages(); lerr == nil {
				for _, l := range langs {
					items = append(items, l+"\tApp catalog locale")
				}
			}
		}
		if includeDevSpecial {
			items = append(items,
				"en-XA\tPseudo-accents & text expansion",
				"ar-XB\tPseudo-RTL bidirectional layout",
				"reset\tRestore system locale",
			)
		}
		return filterPrefix(items, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
}

func completeSigningIdentities(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	items := []string{"-\tAd-hoc local signature"}
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "security", "find-identity", "-v", "-p", "codesigning").Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if q1 := strings.IndexByte(line, '"'); q1 >= 0 {
					if q2 := strings.LastIndexByte(line, '"'); q2 > q1 {
						items = append(items, line[q1+1:q2])
					}
				}
			}
		}
	}
	return filterPrefix(items, toComplete), cobra.ShellCompDirectiveNoFileComp
}

func completeCSV(toComplete string, entries []string) ([]string, cobra.ShellCompDirective) {
	prefix := ""
	cur := toComplete
	used := make(map[string]bool)
	if idx := strings.LastIndexByte(toComplete, ','); idx >= 0 {
		prefix = toComplete[:idx+1]
		cur = toComplete[idx+1:]
		for _, prev := range strings.Split(toComplete[:idx], ",") {
			if p := strings.TrimSpace(prev); p != "" {
				used[p] = true
			}
		}
	}
	var out []string
	for _, entry := range entries {
		val, _, _ := strings.Cut(entry, "\t")
		if used[val] {
			continue
		}
		if strings.HasPrefix(val, cur) {
			out = append(out, prefix+entry)
		}
	}
	return out, cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveNoFileComp
}

func fixedCompletions(entries ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return filterPrefix(entries, toComplete), cobra.ShellCompDirectiveNoFileComp
	}
}

func extCompletions(exts ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return exts, cobra.ShellCompDirectiveFilterFileExt
	}
}

func filterPrefix(entries []string, prefix string) []string {
	if prefix == "" {
		return entries
	}
	var out []string
	for _, e := range entries {
		val, _, _ := strings.Cut(e, "\t")
		if strings.HasPrefix(val, prefix) {
			out = append(out, e)
		}
	}
	return out
}

func findSub(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name || slices.Contains(c.Aliases, name) {
			return c
		}
	}
	return nil
}
