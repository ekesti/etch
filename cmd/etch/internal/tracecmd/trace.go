package tracecmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
)

var durationNanoOpts = json.JoinOptions(
	json.WithMarshalers(json.MarshalToFunc(func(enc *jsontext.Encoder, d time.Duration) error {
		return enc.WriteToken(jsontext.Int(int64(d)))
	})),
	json.WithUnmarshalers(json.UnmarshalFromFunc(func(dec *jsontext.Decoder, d *time.Duration) error {
		var n int64
		if err := json.UnmarshalDecode(dec, &n); err != nil {
			return err
		}
		*d = time.Duration(n)
		return nil
	})),
)

// Run executes the `etch trace` subcommand and returns an exit code.
func Run(args []string) int {
	return runWithIO(args, os.Stdout, os.Stderr)
}

// RunIO executes the `etch trace` subcommand using caller-provided output streams.
func RunIO(args []string, stdout, stderr io.Writer) int {
	return runWithIO(args, stdout, stderr)
}

func runWithIO(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printTraceUsage(stdout)
		return 0
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "export":
		return runExport(args[1:], stdout, stderr)
	case "gen-test":
		return runGenTest(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "etch trace: unknown subcommand %q\n\n", args[0])
		printTraceUsage(stderr)
		return 2
	}
}

func printTraceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: etch trace <command> [flags] <input.json>

Commands:
  export <in.json> [-o|--out <out.perfetto.json>]
      Convert recorded TraceEvent JSON to Chrome/Perfetto Trace Event JSON.
  gen-test <in.json> [-o|--out <out_test.go>] [-pkg <pkg>] [-name <helperName>]
      Generate a Go ui/uitest replay test file from recorded TraceEvent JSON.
`)
}

// ParseTraceEvents reads either a JSON array of probe.TraceEvent or a
// {"events":[...]} envelope as produced by `etch ctl trace stop`.
func ParseTraceEvents(data []byte) ([]probe.TraceEvent, error) {
	ev, _, err := ParseTraceFile(data)
	return ev, err
}

// ParseTraceFile decodes recorded TraceEvents and optional FrameRecords from a trace JSON payload.
func ParseTraceFile(data []byte) ([]probe.TraceEvent, []probe.FrameRecord, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, nil, errors.New("empty trace input")
	}
	if data[0] == '[' {
		var out []probe.TraceEvent
		if err := json.Unmarshal(data, &out, durationNanoOpts); err != nil {
			return nil, nil, err
		}
		return out, nil, nil
	}
	var env struct {
		Events []probe.TraceEvent  `json:"events"`
		Frames []probe.FrameRecord `json:"frames"`
	}
	if err := json.Unmarshal(data, &env, durationNanoOpts); err != nil {
		return nil, nil, err
	}
	return env.Events, env.Frames, nil
}

type perfettoTrace struct {
	TraceEvents []perfettoEvent `json:"traceEvents"`
}

type perfettoEvent struct {
	Name string         `json:"name"`
	Cat  string         `json:"cat"`
	Ph   string         `json:"ph"`
	Ts   int64          `json:"ts"`
	Dur  int64          `json:"dur,omitzero"`
	Pid  int            `json:"pid"`
	Tid  int            `json:"tid"`
	Args map[string]any `json:"args,omitempty"`
}

// ExportPerfettoJSON converts recorded TraceEvents into Chrome/Perfetto Trace Event Format.
func ExportPerfettoJSON(events []probe.TraceEvent, frames ...[]probe.FrameRecord) ([]byte, error) {
	var frameList []probe.FrameRecord
	if len(frames) > 0 {
		frameList = frames[0]
	}
	out := perfettoTrace{
		TraceEvents: make([]perfettoEvent, 0, len(events)+len(frameList)),
	}
	for _, te := range events {
		args := map[string]any{
			"kind": int(te.Event.Kind),
		}
		if te.Event.X != 0 || te.Event.Y != 0 {
			args["x"] = te.Event.X
			args["y"] = te.Event.Y
		}
		if te.Event.DX != 0 || te.Event.DY != 0 {
			args["dx"] = te.Event.DX
			args["dy"] = te.Event.DY
		}
		if te.Event.Key != 0 {
			args["key"] = int(te.Event.Key)
			args["mods"] = int(te.Event.Mods)
		}
		if te.Event.Text != "" {
			args["text"] = te.Event.Text
		}
		out.TraceEvents = append(out.TraceEvents, perfettoEvent{
			Name: surfaceEventKindName(te.Event.Kind),
			Cat:  "input",
			Ph:   "i",
			Ts:   te.OffsetNS / 1000,
			Pid:  1,
			Tid:  1,
			Args: args,
		})
	}
	for _, fr := range frameList {
		durUS := fr.Total.Microseconds()
		if durUS < 0 {
			durUS = 0
		}
		out.TraceEvents = append(out.TraceEvents, perfettoEvent{
			Name: "frame",
			Cat:  "frame",
			Ph:   "X",
			Ts:   fr.Timestamp.Microseconds(),
			Dur:  durUS,
			Pid:  1,
			Tid:  2,
			Args: map[string]any{
				"seq":   fr.Seq,
				"draws": fr.Draws,
			},
		})
	}
	return json.Marshal(out, jsontext.WithIndent("  "), json.Deterministic(true))
}

// GenerateUITest formats a runnable Go helper targeting ekesti.dev/etch/ui/uitest.
func GenerateUITest(events []probe.TraceEvent, pkgName, funcName string) ([]byte, error) {
	if pkgName == "" {
		pkgName = "app_test"
	}
	if funcName == "" {
		funcName = "replayTrace"
	}
	funcName = sanitizeHelperFuncName(funcName)

	var body strings.Builder
	body.WriteString("\tt.Helper()\n")
	if len(events) > 0 {
		body.WriteString("\tvar prevOffsetNS int64\n")
	}
	usesInput := false
	for i := 0; i < len(events); i++ {
		te := events[i]
		// Merge adjacent unmodified primary PointerDown + PointerUp at matching coordinates into ClickAt.
		if te.Event.Kind == input.PointerDown && te.Event.Button == 0 && te.Event.Clicks <= 1 && te.Event.Mods == 0 && i+1 < len(events) {
			next := events[i+1]
			if next.Event.Kind == input.PointerUp && next.Event.Button == 0 &&
				next.Event.X == te.Event.X && next.Event.Y == te.Event.Y &&
				next.Event.Mods == 0 {
				fmt.Fprintf(&body, "\tif dt := %d - prevOffsetNS; dt > 0 { tv.Advance(time.Duration(dt) * time.Nanosecond) }\n", te.OffsetNS)
				fmt.Fprintf(&body, "\tprevOffsetNS = %d\n", next.OffsetNS)
				fmt.Fprintf(&body, "\ttv.ClickAt(%s, %s)\n", fmtFloat(te.Event.X), fmtFloat(te.Event.Y))
				i++
				continue
			}
		}

		fmt.Fprintf(&body, "\tif dt := %d - prevOffsetNS; dt > 0 { tv.Advance(time.Duration(dt) * time.Nanosecond) }\n", te.OffsetNS)
		fmt.Fprintf(&body, "\tprevOffsetNS = %d\n", te.OffsetNS)
		switch te.Event.Kind {
		case input.PointerMove:
			if te.Event.Mods == 0 {
				fmt.Fprintf(&body, "\ttv.MoveTo(%s, %s)\n", fmtFloat(te.Event.X), fmtFloat(te.Event.Y))
				continue
			}
		case input.PointerScroll:
			if te.Event.Mods == 0 {
				fmt.Fprintf(&body, "\ttv.Scroll(%s, %s, %s, %s)\n", fmtFloat(te.Event.X), fmtFloat(te.Event.Y), fmtFloat(te.Event.DX), fmtFloat(te.Event.DY))
				continue
			}
		case input.TextInput:
			if te.Event.Text != "" && !te.Event.Replace {
				fmt.Fprintf(&body, "\ttv.TypeText(%s)\n", strconv.Quote(te.Event.Text))
				continue
			}
		}
		evLit, evUsesInput := formatUITestEventLiteral(te.Event)
		if evUsesInput {
			usesInput = true
		}
		fmt.Fprintf(&body, "\ttv.SendEvent(%s)\n", evLit)
	}
	body.WriteString("\ttv.StepFrame(16 * time.Millisecond)\n")
	body.WriteString("}\n")

	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n", pkgName)
	b.WriteString("import (\n")
	b.WriteString("\t\"testing\"\n")
	b.WriteString("\t\"time\"\n\n")
	if usesInput {
		b.WriteString("\t\"ekesti.dev/etch/sys/input\"\n")
	}
	b.WriteString("\t\"ekesti.dev/etch/ui/uitest\"\n")
	b.WriteString(")\n\n")
	fmt.Fprintf(&b, "func %s(t testing.TB, tv *uitest.TestRoot) {\n", funcName)
	b.WriteString(body.String())

	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("format generated test: %w", err)
	}
	return formatted, nil
}

// sanitizeHelperFuncName ensures the generated 2-arg replay helper name does
// not collide with Go's Test*/Benchmark*/Fuzz*/Example* signatures checked by
// `go vet` (which require a single *testing.T/*testing.B/*testing.F parameter).
func sanitizeHelperFuncName(name string) string {
	for _, pfx := range []string{"Test", "Benchmark", "Fuzz", "Example"} {
		if strings.HasPrefix(name, pfx) {
			rest := name[len(pfx):]
			if rest == "" {
				return "replay" + name
			}
			r, _ := utf8.DecodeRuneInString(rest)
			if !unicode.IsLower(r) {
				return "replay" + name
			}
		}
	}
	return name
}

func formatUITestEventLiteral(ev input.SurfaceEvent) (string, bool) {
	usesInput := false
	fields := []string{"Kind: " + uitestEventKindExpr(ev.Kind)}
	if ev.X != 0 {
		fields = append(fields, "X: "+fmtFloat(ev.X))
	}
	if ev.Y != 0 {
		fields = append(fields, "Y: "+fmtFloat(ev.Y))
	}
	if ev.Button != 0 {
		fields = append(fields, fmt.Sprintf("Button: %d", ev.Button))
	}
	if ev.Buttons != 0 {
		fields = append(fields, fmt.Sprintf("Buttons: %d", ev.Buttons))
	}
	if ev.Clicks != 0 {
		fields = append(fields, fmt.Sprintf("Clicks: %d", ev.Clicks))
	}
	if ev.DX != 0 {
		fields = append(fields, "DX: "+fmtFloat(ev.DX))
	}
	if ev.DY != 0 {
		fields = append(fields, "DY: "+fmtFloat(ev.DY))
	}
	if ev.Precise {
		fields = append(fields, "Precise: true")
	}
	if ev.Momentum {
		fields = append(fields, "Momentum: true")
	}
	if ev.Swipe {
		fields = append(fields, "Swipe: true")
	}
	if ev.ScrollPhase != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("ScrollPhase: input.ScrollPhase(%d)", ev.ScrollPhase))
	}
	if ev.Scale != 0 {
		fields = append(fields, "Scale: "+fmtFloat(ev.Scale))
	}
	if ev.Rotation != 0 {
		fields = append(fields, "Rotation: "+fmtFloat(ev.Rotation))
	}
	if ev.Pointer != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("Pointer: input.PointerKind(%d)", ev.Pointer))
	}
	if ev.Pressure != 0 {
		fields = append(fields, "Pressure: "+fmtFloat(ev.Pressure))
	}
	if ev.Width != 0 {
		fields = append(fields, "Width: "+fmtFloat(ev.Width))
	}
	if ev.Height != 0 {
		fields = append(fields, "Height: "+fmtFloat(ev.Height))
	}
	if ev.Key != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("Key: input.Key(%d)", ev.Key))
	}
	if ev.PhysicalKey != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("PhysicalKey: input.Key(%d)", ev.PhysicalKey))
	}
	if ev.Code != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("Code: input.KeyCode(%d)", ev.Code))
	}
	if ev.Mods != 0 {
		usesInput = true
		fields = append(fields, fmt.Sprintf("Mods: input.Modifiers(%d)", ev.Mods))
	}
	if ev.Repeat {
		fields = append(fields, "Repeat: true")
	}
	if ev.Text != "" {
		fields = append(fields, "Text: "+strconv.Quote(ev.Text))
	}
	if ev.Caret != 0 {
		fields = append(fields, fmt.Sprintf("Caret: %d", ev.Caret))
	}
	if ev.Replace {
		fields = append(fields, "Replace: true")
	}
	if ev.From != 0 {
		fields = append(fields, fmt.Sprintf("From: %d", ev.From))
	}
	if ev.To != 0 {
		fields = append(fields, fmt.Sprintf("To: %d", ev.To))
	}
	if ev.Canceled {
		fields = append(fields, "Canceled: true")
	}
	return "uitest.Event{" + strings.Join(fields, ", ") + "}", usesInput
}

func uitestEventKindExpr(k input.SurfaceEventKind) string {
	switch k {
	case input.SurfaceFrame:
		return "uitest.SurfaceFrame"
	case input.SurfaceResize:
		return "uitest.SurfaceResize"
	case input.PointerMove:
		return "uitest.PointerMove"
	case input.PointerDown:
		return "uitest.PointerDown"
	case input.PointerUp:
		return "uitest.PointerUp"
	case input.PointerCancel:
		return "uitest.PointerCancel"
	case input.PointerLeave:
		return "uitest.PointerLeave"
	case input.PointerScroll:
		return "uitest.PointerScroll"
	case input.PointerZoom:
		return "uitest.PointerZoom"
	case input.KeyPressed:
		return "uitest.KeyPressed"
	case input.KeyReleased:
		return "uitest.KeyReleased"
	case input.ModifiersChanged:
		return "uitest.ModifiersChanged"
	case input.RawKeyPressed:
		return "uitest.RawKeyPressed"
	case input.RawKeyReleased:
		return "uitest.RawKeyReleased"
	case input.TextInput:
		return "uitest.TextInput"
	case input.TextComposition:
		return "uitest.TextComposition"
	case input.SurfaceFocus:
		return "uitest.SurfaceFocus"
	case input.SurfaceBlur:
		return "uitest.SurfaceBlur"
	case input.SurfaceCommand:
		return "uitest.SurfaceCommand"
	case input.SurfaceCommandEnabled:
		return "uitest.SurfaceCommandEnabled"
	case input.FileDragOver:
		return "uitest.FileDragOver"
	case input.FileDragLeave:
		return "uitest.FileDragLeave"
	case input.FileDrop:
		return "uitest.FileDrop"
	case input.AccessibilityOn:
		return "uitest.AccessibilityOn"
	case input.AccessibilityOff:
		return "uitest.AccessibilityOff"
	case input.AccessAction:
		return "uitest.AccessAction"
	case input.SurfaceShown:
		return "uitest.SurfaceShown"
	case input.SurfaceHidden:
		return "uitest.SurfaceHidden"
	case input.DataDragOver:
		return "uitest.DataDragOver"
	case input.DataDragLeave:
		return "uitest.DataDragLeave"
	case input.DataDrop:
		return "uitest.DataDrop"
	case input.SurfaceRenew:
		return "uitest.SurfaceRenew"
	case input.ViewPress:
		return "uitest.ViewPress"
	case input.ViewTabOut:
		return "uitest.ViewTabOut"
	case input.SurfaceLowMemory:
		return "uitest.SurfaceLowMemory"
	case input.ViewKey:
		return "uitest.ViewKey"
	case input.TouchDown:
		return "uitest.TouchDown"
	case input.TouchMove:
		return "uitest.TouchMove"
	case input.TouchUp:
		return "uitest.TouchUp"
	case input.TouchCancel:
		return "uitest.TouchCancel"
	case input.DragRegionAt:
		return "uitest.DragRegionAt"
	case input.PointerLookUp:
		return "uitest.PointerLookUp"
	default:
		return fmt.Sprintf("uitest.EventKind(%d)", k)
	}
}

func fmtFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func surfaceEventKindName(k input.SurfaceEventKind) string {
	switch k {
	case input.PointerMove:
		return "PointerMove"
	case input.PointerDown:
		return "PointerDown"
	case input.PointerUp:
		return "PointerUp"
	case input.PointerScroll:
		return "PointerScroll"
	case input.KeyPressed:
		return "KeyPressed"
	case input.KeyReleased:
		return "KeyReleased"
	case input.TextInput:
		return "TextInput"
	default:
		return fmt.Sprintf("Event(%d)", k)
	}
}

func runExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trace export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var outPath string
	fs.StringVar(&outPath, "o", "", "output Perfetto JSON file path (default stdout)")
	fs.StringVar(&outPath, "out", "", "output Perfetto JSON file path (default stdout)")
	inPath, err := parseFlagAndPositional(fs, args)
	if err != nil || inPath == "" {
		if err != nil {
			fmt.Fprintf(stderr, "etch trace export: %v\n", err)
		} else {
			fmt.Fprintln(stderr, "usage: etch trace export <in.json> [-o|--out <out.perfetto.json>]")
		}
		return 2
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace export: %v\n", err)
		return 1
	}
	events, frames, err := ParseTraceFile(raw)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace export: parse %s: %v\n", inPath, err)
		return 1
	}
	encoded, err := ExportPerfettoJSON(events, frames)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace export: %v\n", err)
		return 1
	}
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			fmt.Fprintf(stderr, "etch trace export: %v\n", err)
			return 1
		}
		if err := os.WriteFile(outPath, append(encoded, '\n'), 0o644); err != nil {
			fmt.Fprintf(stderr, "etch trace export: %v\n", err)
			return 1
		}
		return 0
	}
	_, _ = fmt.Fprintln(stdout, string(encoded))
	return 0
}

func runGenTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trace gen-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var outPath string
	fs.StringVar(&outPath, "o", "", "output Go test file path (default stdout)")
	fs.StringVar(&outPath, "out", "", "output Go test file path (default stdout)")
	pkg := fs.String("pkg", "app_test", "package name for generated test")
	name := fs.String("name", "replayTrace", "test helper function name")
	inPath, err := parseFlagAndPositional(fs, args)
	if err != nil || inPath == "" {
		if err != nil {
			fmt.Fprintf(stderr, "etch trace gen-test: %v\n", err)
		} else {
			fmt.Fprintln(stderr, "usage: etch trace gen-test <in.json> [-o|--out <out_test.go>] [-pkg <pkg>] [-name <helperName>]")
		}
		return 2
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace gen-test: %v\n", err)
		return 1
	}
	events, err := ParseTraceEvents(raw)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace gen-test: parse %s: %v\n", inPath, err)
		return 1
	}
	code, err := GenerateUITest(events, *pkg, *name)
	if err != nil {
		fmt.Fprintf(stderr, "etch trace gen-test: %v\n", err)
		return 1
	}
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			fmt.Fprintf(stderr, "etch trace gen-test: %v\n", err)
			return 1
		}
		if err := os.WriteFile(outPath, code, 0o644); err != nil {
			fmt.Fprintf(stderr, "etch trace gen-test: %v\n", err)
			return 1
		}
		return 0
	}
	_, _ = stdout.Write(code)
	return 0
}

type isBoolFlagger interface {
	IsBoolFlag() bool
}

func parseFlagAndPositional(fs *flag.FlagSet, args []string) (string, error) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && i+1 < len(args) {
				fName := strings.TrimLeft(a, "-")
				fl := fs.Lookup(fName)
				isBool := fName == "h" || fName == "help"
				if fl != nil {
					if bf, ok := fl.Value.(isBoolFlagger); ok && bf.IsBoolFlag() {
						isBool = true
					}
				}
				if !isBool {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	if err := fs.Parse(flags); err != nil {
		return "", err
	}
	if fs.NArg() > 0 {
		return fs.Arg(0), nil
	}
	if len(pos) > 0 {
		return pos[0], nil
	}
	return "", nil
}
