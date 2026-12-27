package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/buildcmd"
	"ekesti.dev/etch/cmd/etch/internal/devcmd"
	"ekesti.dev/etch/cmd/etch/internal/i18ncmd"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
	"ekesti.dev/etch/cmd/etch/internal/keygencmd"
	"ekesti.dev/etch/cmd/etch/internal/pkgcmd"
	"ekesti.dev/etch/cmd/etch/internal/signcmd"
	"ekesti.dev/etch/cmd/etch/internal/tracecmd"
	"ekesti.dev/etch/internal/term"
	"ekesti.dev/etch/internal/version"
)

func newDevCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "dev [flags] [package] [-- app-args...]",
		GroupID: "dev",
		Short:   "Run the app and reload it when files change",
		Long:    "Watch the project and reload the app after each successful build. Use --live to keep the window open across reloads.",
		Example: strings.TrimSpace(`
  $ etch dev
  $ etch dev --live ./cmd/myapp -- --open demo.md
  $ etch dev --overlay damage --probe all
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			var fwd []string
			fwd = append(fwd, forwardChangedFlags(cmd,
				"watch", "watch-tokens", "addr", "probe", "overlay", "interval",
				"tags", "args", "no-reload-state", "live", "live-diff", "no-tier0", "devtools", "replay", "verbose", "background",
			)...)
			if f := cmd.Root().PersistentFlags().Lookup("no-color"); f != nil && f.Changed && f.Value.String() == "true" {
				fwd = append(fwd, "--no-color")
			}
			dash := cmd.ArgsLenAtDash()
			if dash >= 0 {
				fwd = append(fwd, args[:dash]...)
				fwd = append(fwd, "--")
				fwd = append(fwd, args[dash:]...)
			} else {
				fwd = append(fwd, args...)
			}
			return commandError(devcmd.Run(fwd, cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	}
	f := cmd.Flags()
	f.StringSlice("watch", nil, "directory to watch (repeatable)")
	f.StringSlice("watch-tokens", nil, "JSON token file to patch without rebuilding")
	f.String("addr", "", "control socket/address (default auto-managed)")
	f.String("probe", "default", "probe mask: off, default, all, or a comma-separated list")
	f.String("overlay", "off", "overlay: off, damage, clips, rebuilds, layout, hits, all")
	f.Duration("interval", 120*time.Millisecond, "file watcher poll interval")
	f.String("tags", "", "additional go build -tags")
	f.String("args", "", "space-separated arguments forwarded to child app")
	f.Bool("no-reload-state", false, "disable automatic state handover across restarts")
	f.Bool("live", false, "keep the app window open across reloads")
	f.Bool("verbose", false, "show code generation, build and swap times, and new PIDs")
	f.Bool("live-diff", false, "flash changed UI regions across --live reloads")
	f.Bool("no-tier0", false, "rebuild instead of patching literals in --live mode")
	f.Bool("devtools", false, "attach visual DevTools workbench window in non-live dev mode")
	f.Bool("background", false, "start without stealing OS foreground focus (sets ETCH_BACKGROUND=1)")
	f.String("replay", "", "path to recorded trace JSON to replay on launch and reloads")
	return cmd
}

func newDevToolsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "devtools [flags]",
		GroupID: "dev",
		Short:   "Open the visual DevTools Workbench attached to a running Etch app",
		Long:    "Attaches the visual Etch DevTools Workbench window directly to any running non-live `etch dev` or `ETCH_PROBE_ADDR` control socket.",
		Args:    cobra.NoArgs,
		Example: strings.TrimSpace(`
  $ etch devtools
  $ etch devtools --addr 127.0.0.1:6061
`),
		RunE: func(cmd *cobra.Command, _ []string) error {
			fwd := forwardChangedFlags(cmd, "addr", "title", "width", "height", "interval")
			return commandError(devcmd.RunDevTools(fwd, cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	}
	f := cmd.Flags()
	f.String("addr", "", "control socket/address (auto-discovered if omitted)")
	f.String("title", "Etch DevTools", "DevTools window title")
	f.Int("width", 520, "initial window width in DIPs")
	f.Int("height", 760, "initial window height in DIPs")
	f.Duration("interval", 500*time.Millisecond, "live refresh interval")
	return cmd
}

func newTraceCmd() *cobra.Command {
	parent := &cobra.Command{
		Use:                        "trace",
		GroupID:                    "dev",
		Short:                      "Export traces to Perfetto JSON or Go tests",
		SuggestionsMinimumDistance: 2,
		RunE:                       requireSubcommandRunE,
		Example: strings.TrimSpace(`
  $ etch trace export trace.json -o trace.perfetto.json
  $ etch trace gen-test trace.json -o replay_test.go --name replayFlow
`),
	}
	var exportOut, testOut, pkg, name string
	exportCmd := &cobra.Command{
		Use:   "export <input.json>",
		Short: "Convert recorded TraceEvent JSON to Chrome/Perfetto Trace Event JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := tracecmd.Export(args[0])
			if err != nil {
				return commandError(err)
			}
			return writeTrace(cmd, exportOut, data)
		},
	}
	exportCmd.Flags().StringVarP(&exportOut, "out", "o", "", "write Perfetto JSON to a file instead of stdout")

	genCmd := &cobra.Command{
		Use:   "gen-test <input.json>",
		Short: "Generate a Go ui/uitest replay test file from recorded TraceEvent JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := tracecmd.GenTest(args[0], pkg, name)
			if err != nil {
				return commandError(err)
			}
			return writeTrace(cmd, testOut, data)
		},
	}
	genCmd.Flags().StringVarP(&testOut, "out", "o", "", "write Go code to a file instead of stdout")
	genCmd.Flags().StringVar(&pkg, "pkg", "app_test", "Go package for the generated test")
	genCmd.Flags().StringVar(&name, "name", "replayTrace", "name of the replay helper")

	parent.AddCommand(exportCmd, genCmd)
	return parent
}

func writeTrace(cmd *cobra.Command, path string, data []byte) error {
	if path == "" {
		_, err := cmd.OutOrStdout().Write(data)
		return commandError(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return commandError(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return commandError(err)
	}
	result(cmd, "Wrote", path)
	return nil
}

func newBuildCmd() *cobra.Command {
	var opts buildcmd.Options
	var schemesRaw string

	cmd := &cobra.Command{
		Use:     "build [flags] [package]",
		GroupID: "build",
		Short:   "Build a release binary or app bundle",
		Long:    "Builds a production Etch binary or OS bundle using defaults from etch.json (compiling icons, resources, .lproj localizations, and i18n catalogs automatically).",
		Args:    cobra.MaximumNArgs(1),
		Example: strings.TrimSpace(`
  $ etch build --bundle
  $ etch build --bundle --platform darwin/universal
  $ etch build --release --platform darwin/arm64,darwin/amd64 --version 1.2.0
  $ etch build --bundle -o dist/Demo.app ./cmd/demo
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			runOpts := opts
			runOpts.WorkDir = wd
			if len(args) > 0 {
				runOpts.Pkg = args[0]
			}
			runOpts.URLSchemes = splitList(schemesRaw)
			runOpts.Warn = warningPrinter(cmd)
			start := time.Now()
			res, err := buildcmd.ExecuteAll(runOpts)
			if err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			st := stylerFor(cmd.OutOrStdout(), cmd)
			dur := st.Success(term.Elapsed(time.Since(start)))
			if len(res.Artifacts) == 1 {
				result(cmd, "Built", st.Bold(res.Artifacts[0]), dur)
			} else {
				result(cmd, "Built "+term.Count(len(res.Artifacts), "artifact"), dur)
				for _, target := range res.Artifacts {
					fmt.Fprintln(cmd.OutOrStdout(), "    "+target)
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&opts.Out, "out", "o", "", "output binary, bundle path, or directory")
	f.StringVar(&opts.Tags, "tags", "", "build tags forwarded to go build")
	f.StringVar(&opts.LDFlags, "ldflags", "", "additional ldflags")
	f.BoolVar(&opts.Strip, "strip", true, "strip DWARF/symbol tables (-s -w)")
	f.BoolVar(&opts.Bundle, "bundle", false, "package output for target OS (.app / .exe / .AppDir; full release if updates configured)")
	f.BoolVar(&opts.Release, "release", false, "build full release deliverables (installers, signed update archives, deltas, manifests, SHA256SUMS)")
	f.StringVar(&opts.AppName, "name", "", "application display/bundle name")
	f.StringVar(&opts.BundleID, "id", "", "bundle identifier")
	f.StringVar(&opts.Version, "version", "", "bundle version string (leading v optional)")
	f.StringVar(&opts.Icon, "icon", "", "application icon (.png, .icns, .ico, .svg, or .icon)")
	f.BoolVar(&opts.Console, "console", false, "keep Windows console subsystem instead of -H=windowsgui")
	f.StringVar(&schemesRaw, "url-scheme", "", "comma-separated custom URL schemes")
	f.StringVar(&opts.Platform, "platform", "", "comma-separated target platforms GOOS/GOARCH (e.g. darwin/arm64,darwin/amd64)")
	f.StringVar(&opts.ConfigPath, "config", "", "path to etch.json")
	f.BoolVar(&opts.NoI18n, "no-i18n", false, "skip automatic i18n catalog compilation")
	f.BoolVar(&opts.NoShaders, "no-shaders", false, "skip automatic *.etch.wgsl AOT shader compilation")
	f.BoolVar(&opts.SkipSign, "skip-sign", false, "skip code signing and notarization")
	f.StringVar(&opts.Sign, "sign", "", `signing identity for macOS (default $ETCH_APPLE_SIGN_IDENTITY, macos.signingIdentity, or "-" ad-hoc)`)
	f.BoolVar(&opts.Notarize, "notarize", false, "notarize macOS .app and .dmg with Apple notary service")
	f.BoolVar(&opts.SkipNotarize, "skip-notarize", false, "skip notarization even when macos.notarize is set")
	f.BoolVar(&opts.SkipDMG, "skip-dmg", false, "skip macOS .dmg creation in release mode")
	f.BoolVar(&opts.SkipInstaller, "skip-installer", false, "skip Windows NSIS installer creation in release mode")
	f.StringVar(&opts.UpdateKey, "update-key", "", "Ed25519 update private key or key file path (overrides $ETCH_UPDATER_PRIVATE_KEY)")
	return cmd
}

func newKeygenCmd() *cobra.Command {
	var opts keygencmd.Options
	cmd := &cobra.Command{
		Use:     "keygen [flags]",
		GroupID: "build",
		Short:   "Generate an Ed25519 key pair for signed application updates",
		Long:    "Generates etch-update.key (0600) and etch-update.pub (0644) for signing update manifests, archives, and VCDIFF deltas, and prints the etch.json updates snippet.",
		Args:    cobra.NoArgs,
		Example: strings.TrimSpace(`
  $ etch keygen
  $ etch keygen -o ./keys
  $ etch keygen -o ./keys --force
`),
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := keygencmd.Generate(opts)
			if err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			keygencmd.WriteSummary(cmd.OutOrStdout(), stylerFor(cmd.OutOrStdout(), cmd), res)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&opts.OutDir, "out", "o", keygencmd.DefaultDir(), "directory to write etch-update.key and etch-update.pub")
	f.BoolVar(&opts.Force, "force", false, "overwrite existing keys")
	return cmd
}

func newShadersCmd() *cobra.Command {
	var opts buildcmd.ShaderOptions
	cmd := &cobra.Command{
		Use:     "shaders [flags] [dir]",
		GroupID: "build",
		Short:   "Compile *.etch.wgsl to SPIR-V, MSL, and HLSL",
		Long:    "Discovers *.etch.wgsl files recursively, compiles them with pure-Go naga to SPIR-V 1.6, MSL 3.0 (plus optional MTLLib), and HLSL SM 5.1, and emits OS-build-tagged shaders*_gen.go files per package.",
		Args:    cobra.MaximumNArgs(1),
		Example: strings.TrimSpace(`
  $ etch shaders
  $ etch shaders ./internal/ui
  $ etch shaders --no-cache
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			runOpts := opts
			runOpts.WorkDir = wd
			if cfg, cerr := appconfig.Load(wd); cerr == nil && cfg != nil {
				if strings.TrimSpace(cfg.MacOS.MinVersion) != "" {
					runOpts.MacOSMinVersion = cfg.MacOS.MinVersion
				}
				if root := cfg.Root(); root != "" {
					runOpts.CacheDir = filepath.Join(root, ".etch", "cache", "shaders")
				}
			}
			if runOpts.CacheDir == "" {
				runOpts.CacheDir = filepath.Join(wd, ".etch", "cache", "shaders")
			}
			if len(args) > 0 {
				runOpts.WorkDir = args[0]
			}
			res, err := buildcmd.CompileShadersContext(cmd.Context(), runOpts)
			if err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			if len(res.Shaders) == 0 {
				result(cmd, "Shaders", "No *.etch.wgsl files found")
				return nil
			}
			result(cmd, term.Count(len(res.Shaders), "shader"), fmt.Sprintf("%d compiled, %d cached", res.Compiled, res.CacheHits), term.Count(len(res.Generated), "file")+" updated")
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.NoCache, "no-cache", false, "bypass .etch/cache/shaders incremental cache")
	f.BoolVar(&opts.ForceMTLLib, "force-metallib", false, "fail if macOS xcrun metal/metallib toolchain is unavailable")
	f.BoolVar(&opts.DisableMTLLib, "no-metallib", false, "embed MSL source on darwin instead of invoking xcrun metal")
	return cmd
}

func newIconCmd() *cobra.Command {
	var opts iconcmd.Options
	cmd := &cobra.Command{
		Use:     "icon [flags]",
		GroupID: "build",
		Short:   "Convert app icons to .car, .icns, .ico, or .png",
		Example: strings.TrimSpace(`
  $ etch icon --out dist/icons
  $ etch icon --in assets/icon.png --format icns,ico --out dist/icons
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Warn = warningPrinter(cmd)
			paths, err := iconcmd.Compile(opts)
			if err != nil {
				return commandError(err)
			}
			for _, path := range paths {
				result(cmd, "Wrote", path)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.In, "in", "", "input icon (.icon directory, .png, .svg, .icns, .ico, or .car)")
	f.StringVar(&opts.PNG, "png", "", "optional square PNG source for Windows/Linux fallbacks")
	f.StringVarP(&opts.Out, "out", "o", "dist/icons", "output directory for compiled icons")
	f.StringVar(&opts.Format, "format", "", "comma-separated formats: car,icns,ico,png")
	f.StringVar(&opts.MinMacOS, "min-macos", "", "minimum macOS deployment target for actool")
	return cmd
}

func newSignCmd() *cobra.Command {
	var opts signcmd.Options
	cmd := &cobra.Command{
		Use:     "sign [flags] <artifact>",
		GroupID: "build",
		Short:   "Sign and verify a bundle or binary",
		Long:    "Signs a macOS .app/.dmg (bottom-up nested binaries, hardened runtime, optional entitlements) or Windows .exe using flags or ETCH_APPLE_SIGN_IDENTITY / ETCH_WINDOWS_CERT.",
		Args:    cobra.ExactArgs(1),
		Example: strings.TrimSpace(`
  $ etch sign dist/darwin-arm64/MyApp.app
  $ etch sign --identity "Developer ID Application: Acme (TEAM)" dist/darwin-arm64/MyApp.app
  $ etch sign --verify dist/darwin-arm64/MyApp.app
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Artifact = args[0]
			opts.Warn = warningPrinter(cmd)
			if err := signcmd.Sign(opts); err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			if opts.VerifyOnly {
				result(cmd, "Verified", opts.Artifact)
			} else {
				result(cmd, "Signed", opts.Artifact)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Identity, "identity", "", `signing identity (default $ETCH_APPLE_SIGN_IDENTITY, macos.signingIdentity, or "-" ad-hoc)`)
	f.StringVar(&opts.Entitlements, "entitlements", "", "path to the macOS entitlements plist")
	f.BoolVar(&opts.VerifyOnly, "verify", false, "verify existing signature without re-signing")
	f.BoolVar(&opts.NoVerify, "no-verify", false, "skip strict verification after signing")
	f.StringVar(&opts.WindowsCert, "cert", "", "Windows .pfx certificate (default $ETCH_WINDOWS_CERT)")
	f.StringVar(&opts.WindowsCertPassword, "cert-password", "", "Windows certificate password")
	f.StringVar(&opts.WindowsTimestampURL, "timestamp-url", "", "RFC 3161 timestamp server URL")
	f.StringVar(&opts.ConfigPath, "config", "", "path to etch.json")
	return cmd
}

func newNotarizeCmd() *cobra.Command {
	var opts signcmd.NotarizeOptions
	cmd := &cobra.Command{
		Use:     "notarize [flags] <.app|.dmg|.pkg|.zip>",
		GroupID: "build",
		Short:   "Notarize a macOS app, installer, or archive",
		Long:    "Submits a macOS .app, .dmg, .pkg, or .zip via xcrun notarytool using App Store Connect API key ($ETCH_APPLE_API_KEY + $ETCH_APPLE_API_KEY_ID), Apple ID, or keychain profile, printing Apple logs automatically on failure.",
		Args:    cobra.ExactArgs(1),
		Example: strings.TrimSpace(`
  $ ETCH_APPLE_API_KEY=... ETCH_APPLE_API_KEY_ID=... etch notarize dist/MyApp.dmg
  $ etch notarize --keychain-profile my-notary dist/MyApp.app
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Artifact = args[0]
			if err := signcmd.Notarize(opts); err != nil {
				return &exitError{code: 1, msg: err.Error()}
			}
			result(cmd, "Notarized", opts.Artifact)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Key, "key", "", "App Store Connect API key path, PEM, or base64 ($ETCH_APPLE_API_KEY)")
	f.StringVar(&opts.KeyID, "key-id", "", "App Store Connect API key ID ($ETCH_APPLE_API_KEY_ID)")
	f.StringVar(&opts.Issuer, "issuer", "", "App Store Connect issuer UUID ($ETCH_APPLE_API_ISSUER)")
	f.StringVar(&opts.AppleID, "apple-id", "", "Apple ID email ($ETCH_APPLE_ID)")
	f.StringVar(&opts.AppPassword, "app-password", "", "app-specific password ($ETCH_APPLE_APP_PASSWORD)")
	f.StringVar(&opts.TeamID, "team-id", "", "Apple Developer Team ID ($ETCH_APPLE_TEAM_ID)")
	f.StringVar(&opts.KeychainProfile, "keychain-profile", "", "keychain profile for notarytool ($ETCH_APPLE_KEYCHAIN_PROFILE)")
	f.StringVar(&opts.Keychain, "keychain", "", "keychain path for --keychain-profile")
	f.BoolVar(&opts.NoStaple, "no-staple", false, "skip xcrun stapler staple after Accepted verdict")
	return cmd
}

func newPackageCmd() *cobra.Command {
	var opts pkgcmd.Options
	cmd := &cobra.Command{
		Use:     "package [flags] <bundle-or-exe>",
		GroupID: "build",
		Short:   "Create a .dmg, .tar.gz, .deb, .rpm, or .zip",
		Args:    cobra.ExactArgs(1),
		Example: strings.TrimSpace(`
  $ etch package --checksums dist/darwin-arm64/MyApp.app
  $ etch package --format tar.gz,deb,rpm --arch amd64 dist/linux-amd64/MyApp.AppDir
`),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Artifact = strings.TrimSpace(args[0])
			if opts.Artifact == "" {
				return fmt.Errorf("artifact path must not be empty")
			}
			opts.Warn = warningPrinter(cmd)
			paths, err := pkgcmd.Package(opts)
			if err != nil {
				return commandError(err)
			}
			for _, path := range paths {
				result(cmd, "Packaged", path)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Format, "format", "", "comma-separated formats: dmg, tar.gz, deb, rpm, zip")
	f.StringVarP(&opts.Out, "out", "o", "", "output directory (default artifact parent)")
	f.StringVar(&opts.Arch, "arch", runtime.GOARCH, "target architecture label (arm64, amd64, universal)")
	f.StringVar(&opts.VolumeName, "volume-name", "", "volume name for the macOS DMG")
	f.StringVar(&opts.Sign, "sign", "", "signing identity for output package")
	f.BoolVar(&opts.Notarize, "notarize", false, "notarize .app before DMG and resulting .dmg")
	f.BoolVar(&opts.Checksums, "checksums", false, "write SHA256SUMS manifest")
	f.StringVar(&opts.ConfigPath, "config", "", "path to etch.json")
	return cmd
}

func splitList(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func newI18nCmd() *cobra.Command {
	parent := &cobra.Command{
		Use:                        "i18n",
		GroupID:                    "tools",
		Short:                      "Compile, sync, check, and extract multi-locale catalogs",
		Long:                       "Compiles locales/*.json into zero-alloc static Go tables, syncs translation drift with .i18n-state.json, validates ICU placeholders/plurals, and extracts inline i18n.T(...) calls. Defaults read automatically from etch.json.",
		SuggestionsMinimumDistance: 2,
		RunE:                       requireSubcommandRunE,
		Example: strings.TrimSpace(`
  $ etch i18n gen
  $ etch i18n sync
  $ etch i18n check --strict
  $ etch i18n extract --scan ./internal
`),
	}

	var dir, source, state string
	var lookup, strict bool
	var gen i18ncmd.GenOptions
	var scanCheck, scanExtract string
	applyConfig := func(cmd *cobra.Command, _ []string) error {
		cfg, err := appconfig.Load(".")
		if err != nil {
			return commandError(err)
		}
		if c := cfg.I18n; c != nil {
			f := cmd.Flags()
			if !f.Changed("dir") && c.Dir != "" {
				dir = c.Dir
			}
			if !f.Changed("source") && c.Source != "" {
				source = c.Source
			}
			if !f.Changed("lookup") {
				lookup = c.Lookup
			}
		}
		return nil
	}
	genCmd := &cobra.Command{
		Use:   "gen",
		Short: "Compile locales/*.json into zero-alloc Go catalog code",
		RunE: func(cmd *cobra.Command, args []string) error {
			gen.Dir, gen.Source, gen.Lookup = dir, source, lookup
			res, err := i18ncmd.Generate(gen)
			if err != nil {
				return commandError(err)
			}
			result(cmd, "Generated", res.OutPath, term.Count(res.Messages, "message"), strings.Join(res.Languages, ", "))
			return nil
		},
	}
	genCmd.Flags().StringVar(&gen.Pkg, "pkg", "", "Go package name (defaults to dir base)")
	genCmd.Flags().StringVarP(&gen.Out, "out", "o", "catalog_gen.go", "output Go file inside dir")
	genCmd.Flags().BoolVar(&lookup, "lookup", false, "generate Has, Lookup, and FormatWith helpers")

	syncCmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync target locale files with source, trim plurals, and track drift",
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := i18ncmd.Sync(i18ncmd.SyncOptions{Dir: dir, Source: source, StateFile: state})
			if err != nil {
				return commandError(err)
			}
			result(cmd, "Synced "+term.Count(len(res.Targets), "locale"))
			for _, t := range res.Targets {
				fmt.Fprintf(cmd.OutOrStdout(), "      %s  %d added, %d removed, %d need review\n", t.Locale, t.Added, t.Removed, t.NeedsReview)
			}
			return nil
		},
	}

	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "Validate ICU syntax, placeholder parity, plurals, and unused keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := i18ncmd.Check(i18ncmd.CheckOptions{Dir: dir, Source: source, StateFile: state, ScanDirs: splitList(scanCheck), Strict: strict})
			if err != nil {
				return commandError(err)
			}
			warn := warningPrinter(cmd)
			for _, msg := range res.Warnings {
				warn(msg)
			}
			if len(res.Errors) > 0 {
				return commandError(fmt.Errorf("%s\n    %s", term.Count(len(res.Errors), "catalog error"), strings.Join(res.Errors, "\n    ")))
			}
			result(cmd, "Checked "+term.Count(res.Messages, "message"), strings.Join(res.Languages, ", "))
			return nil
		},
	}
	checkCmd.Flags().StringVar(&scanCheck, "scan", "", "comma-separated directories to scan for unused keys")
	checkCmd.Flags().BoolVar(&strict, "strict", false, "fail if any entry is untranslated or needs_review")

	extractCmd := &cobra.Command{
		Use:   "extract",
		Short: `Extract i18n.T("...") inline strings from Go files into source catalog`,
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := i18ncmd.Extract(i18ncmd.ExtractOptions{Dir: dir, Source: source, StateFile: state, ScanDirs: splitList(scanExtract)})
			if err != nil {
				return commandError(err)
			}
			result(cmd, "Extracted "+term.Count(res.Found, "string"), fmt.Sprintf("%d added to %s", res.Added, res.SourceFile))
			return nil
		},
	}
	extractCmd.Flags().StringVar(&scanExtract, "scan", ".", "comma-separated directories to scan")

	for _, cmd := range []*cobra.Command{genCmd, syncCmd, checkCmd, extractCmd} {
		cmd.PreRunE = applyConfig
		cmd.Flags().StringVar(&dir, "dir", "locales", "catalogs directory")
		cmd.Flags().StringVar(&source, "source", "en", "source locale tag")
		if cmd != genCmd {
			cmd.Flags().StringVar(&state, "state", ".i18n-state.json", "drift state file inside dir")
		}
		parent.AddCommand(cmd)
	}
	return parent
}

func newVersionCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:     "version",
		GroupID: "tools",
		Short:   "Print the Etch version and host platform",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := cmd.OutOrStdout()
			if jsonOut {
				info := struct {
					Version string `json:"version"`
					OS      string `json:"os"`
					Arch    string `json:"arch"`
				}{version.Resolved(), runtime.GOOS, runtime.GOARCH}
				return commandError(json.MarshalEncode(jsontext.NewEncoder(w), info))
			}
			st := stylerFor(w, cmd)
			_, err := fmt.Fprintln(w, st.Title("etch"), version.String(), st.Dim(runtime.GOOS+"/"+runtime.GOARCH))
			return commandError(err)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print version and platform as JSON")
	return cmd
}
