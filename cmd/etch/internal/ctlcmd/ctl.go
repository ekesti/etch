package ctlcmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/internal/rt/probe/ctl"

	"ekesti.dev/etch/cmd/etch/internal/term"
)

type ctlCLIOpts struct {
	addr        string
	jsonOut     bool
	noColor     bool
	since       string
	sinceSet    bool
	limit       int
	limitSet    bool
	maxDepth    int
	maxChildren int
	filter      string
	outPath     string
	timeout     time.Duration
	timeoutSet  bool
	interactive bool
	flat        bool
	help        bool
}

func defaultCtlCLIOpts() ctlCLIOpts {
	return ctlCLIOpts{
		limit:       20,
		maxDepth:    -1,
		maxChildren: -1,
	}
}

func parseCtlArgs(args []string) (ctlCLIOpts, []string, error) {
	opts := defaultCtlCLIOpts()
	var pos []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		// Do not intercept flags belonging to "raw <command...>".
		if len(pos) > 0 && strings.EqualFold(pos[0], "raw") {
			pos = append(pos, args[i:]...)
			break
		}

		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" || isFiniteNumber(a) {
			pos = append(pos, a)
			continue
		}

		name, val, hasEq := strings.Cut(strings.TrimLeft(a, "-"), "=")
		nextVal := func() (string, error) {
			if hasEq {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", a)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "h", "help":
			opts.help = true
		case "addr":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.addr = v
		case "json":
			opts.jsonOut = true
		case "no-color":
			opts.noColor = true
		case "i", "interactive":
			opts.interactive = true
		case "flat", "no-interactive":
			opts.flat = true
		case "filter":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.filter = v
		case "o", "out":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.outPath = v
		case "timeout":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			ms, derr := parseDurationMS(v)
			if derr != nil || ms <= 0 {
				return opts, nil, fmt.Errorf("invalid --timeout %q", v)
			}
			opts.timeout = time.Duration(ms) * time.Millisecond
			opts.timeoutSet = true
		case "since":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			opts.since = v
			opts.sinceSet = true
		case "limit":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 0 {
				return opts, nil, fmt.Errorf("invalid --limit %q", v)
			}
			opts.limit = n
			opts.limitSet = true
		case "depth":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 0 {
				return opts, nil, fmt.Errorf("invalid --depth %q", v)
			}
			opts.maxDepth = n
		case "max-children":
			v, err := nextVal()
			if err != nil {
				return opts, nil, err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 0 {
				return opts, nil, fmt.Errorf("invalid --max-children %q", v)
			}
			opts.maxChildren = n
		default:
			if len(pos) > 0 {
				// Forward unknown command-specific flags directly to the ctl command.
				pos = append(pos, a)
				continue
			}
			return opts, nil, fmt.Errorf("unknown flag %q", a)
		}
	}
	return opts, pos, nil
}

func Run(args []string) int {
	return runWithIO(args, os.Stdin, os.Stdout, os.Stderr)
}

// RunIO executes `etch ctl` using caller-provided standard I/O streams.
func RunIO(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWithIO(args, stdin, stdout, stderr)
}

func runWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, rest, err := parseCtlArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "etch ctl: %v\n", err)
		return 2
	}
	if opts.help || len(rest) == 0 {
		printCtlUsage(stdout)
		if opts.help {
			return 0
		}
		return 2
	}

	sub := strings.ToLower(rest[0])
	switch sub {
	case "shot":
		sub = ctl.CmdScreenshot
		rest[0] = sub
	case "click", "rclick", "dblclick", "hover", "move", "type", "key", "scroll", "drag":
		rest[0] = sub
		rest = append([]string{ctl.CmdInput}, rest...)
		sub = ctl.CmdInput
	case "when":
		sub = ctl.CmdRule
		rewritten := []string{ctl.CmdRule, "add"}
		if len(rest) > 1 && !strings.HasPrefix(rest[1], "-") && !strings.HasPrefix(strings.TrimSpace(rest[1]), "{") {
			rewritten = append(rewritten, "--on", rest[1])
			rewritten = append(rewritten, rest[2:]...)
		} else {
			rewritten = append(rewritten, rest[1:]...)
		}
		rest = rewritten
	}
	st := term.NewStyler(stdout, opts.noColor)
	if sub == "sessions" {
		return runCtlSessions(rest[1:], opts.jsonOut, st, stdout, stderr)
	}
	if sub == "raw" && len(rest) < 2 {
		fmt.Fprintln(stderr, "usage: etch ctl raw <command...>")
		return 2
	}

	var (
		cmdLine    string
		cmdTimeout time.Duration
		waitDur    time.Duration
		hasRuleWt  bool
	)
	if sub != "stream" && sub != ctl.CmdDiag {
		var uerr error
		switch sub {
		case ctl.CmdScreenshot:
			cmdLine, uerr = buildScreenshotCommand(rest, opts)
			cmdTimeout = 15 * time.Second
		case ctl.CmdChain:
			cmdLine, cmdTimeout, uerr = buildChainCommand(rest, opts)
		case ctl.CmdRule:
			cmdLine, cmdTimeout, waitDur, hasRuleWt, uerr = buildRuleCommand(rest, opts)
		default:
			cmdLine, uerr = buildCtlCommand(sub, rest, opts)
		}
		if uerr != nil {
			fmt.Fprintf(stderr, "etch ctl: %v\n", uerr)
			return 2
		}
	}

	addr, addrErr := resolveCtlAddr(opts.addr)
	if addrErr != nil {
		fmt.Fprintf(stderr, "etch ctl: %v\n", addrErr)
		return 1
	}
	if addr == "" {
		fmt.Fprintln(stderr, "etch ctl: no active dev/probe session found (set --addr, ETCH_DEV_CTL, or start 'go tool etch dev')")
		return 1
	}

	var dialTimeout time.Duration
	if opts.timeoutSet {
		dialTimeout = opts.timeout
	}
	cl, err := ctl.DialTimeout(addr, dialTimeout)
	if err != nil {
		fmt.Fprintf(stderr, "etch ctl: dial %s: %v\n", addr, err)
		return 1
	}
	defer cl.Close()

	if opts.timeoutSet {
		cl.SetCommandTimeout(opts.timeout)
	} else if cmdTimeout > 0 {
		cl.SetCommandTimeout(cmdTimeout)
	}

	width := 0
	if outFile, ok := stdout.(*os.File); ok {
		width, _ = term.Size(int(outFile.Fd()))
	}
	formatOpts := ctlFormatOpts{
		Limit:       opts.limit,
		MaxDepth:    opts.maxDepth,
		MaxChildren: opts.maxChildren,
		Filter:      opts.filter,
		Width:       width,
	}
	if (sub == ctl.CmdInput || sub == ctl.CmdJank || sub == ctl.CmdTasks) && !opts.limitSet {
		for _, a := range rest[1:] {
			if n, perr := strconv.Atoi(a); perr == nil && n >= 0 {
				formatOpts.Limit = n
				break
			}
		}
	}

	if sub == "stream" {
		return runCtlStream(cl, rest[1:], opts.jsonOut, st, stdout, stderr)
	}
	if sub == ctl.CmdDiag {
		if len(rest) > 1 {
			fmt.Fprintln(stderr, "usage: etch ctl diag")
			return 2
		}
		return runCtlDiag(cl, opts.jsonOut, st, formatOpts, stdout)
	}

	resp, err := cl.Command(cmdLine)
	if err != nil {
		fmt.Fprintf(stderr, "etch ctl: %v\n", err)
		return 1
	}
	if !resp.OK {
		errMsg := resp.Error
		if strings.Contains(errMsg, "unknown command") && !strings.Contains(errMsg, "did you mean") {
			if hint := ctl.SuggestCommand(sub, nil); hint != "" {
				errMsg = fmt.Sprintf("%s — did you mean %q?", errMsg, hint)
			}
		}
		if opts.jsonOut {
			resp.Error = errMsg
			fmt.Fprintln(stderr, marshalJSONLine(resp))
		} else {
			fmt.Fprintf(stderr, "%s %s\n", st.BoldRed("etch ctl:"), errMsg)
		}
		return 1
	}

	if hasRuleWt {
		var added ctl.RuleStatus
		if uerr := json.Unmarshal(resp.Data, &added); uerr != nil || added.ID == "" {
			fmt.Fprintf(stderr, "etch ctl: rule add response missing id: %v\n", uerr)
			return 1
		}
		waitLine := fmt.Sprintf("%s wait %s %d", ctl.CmdRule, added.ID, max(int(waitDur.Milliseconds()), 1000))
		resp, err = cl.Command(waitLine)
		if err != nil {
			fmt.Fprintf(stderr, "etch ctl: %v\n", err)
			return 1
		}
		if !resp.OK {
			if opts.jsonOut {
				fmt.Fprintln(stderr, marshalJSONLine(resp))
			} else {
				fmt.Fprintf(stderr, "%s %s\n", st.BoldRed("etch ctl:"), resp.Error)
			}
			return 1
		}
	}

	exitCode := 0
	if sub == ctl.CmdChain {
		var cr ctl.ChainResult
		if json.Unmarshal(resp.Data, &cr) == nil && !cr.OK {
			exitCode = 1
		}
	} else if sub == ctl.CmdRule && hasJSONKey(resp.Data, "fire_id", "chain") {
		var fr ctl.RuleFireRecord
		if json.Unmarshal(resp.Data, &fr) == nil && !fr.Chain.OK {
			exitCode = 1
		}
	}

	if opts.jsonOut {
		if sub == "trace" && len(rest) >= 2 && strings.EqualFold(rest[1], "stop") && opts.outPath != "" {
			if err := writeTraceOutFile(opts.outPath, resp.Data); err != nil {
				fmt.Fprintf(stderr, "etch ctl: write %s: %v\n", opts.outPath, err)
				return 1
			}
		}
		fmt.Fprintln(stdout, marshalJSONLine(resp))
		return exitCode
	}

	if sub == "trace" && len(rest) >= 2 && strings.EqualFold(rest[1], "stop") && opts.outPath != "" {
		if err := writeTraceOutFile(opts.outPath, resp.Data); err != nil {
			fmt.Fprintf(stderr, "etch ctl: write %s: %v\n", opts.outPath, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s %s\n", st.Green("wrote trace:"), opts.outPath)
		return 0
	}

	if sub == "tree" {
		var nodes []ctlTreeNode
		if err := json.Unmarshal(resp.Data, &nodes); err == nil {
			inFile, okIn := stdin.(*os.File)
			outFile, okOut := stdout.(*os.File)
			tty := okIn && okOut && term.IsTerminal(inFile) && term.IsTerminal(outFile)
			enterInteractive := opts.interactive && !opts.flat
			if enterInteractive && !tty {
				fmt.Fprintln(stderr, "etch ctl: -i requested without TTY, falling back to formatted tree")
				enterInteractive = false
			}
			if enterInteractive {
				var clMu sync.Mutex
				highlightFn := func(id uint64) {
					clMu.Lock()
					defer clMu.Unlock()
					if id == 0 {
						cl.SetCommandTimeout(200 * time.Millisecond)
						_, _ = cl.Command("highlight off")
						cl.SetCommandTimeout(opts.timeout)
						return
					}
					_, _ = cl.Command(fmt.Sprintf("highlight %d", id))
				}
				refreshFn := func() ([]ctlTreeNode, error) {
					clMu.Lock()
					defer clMu.Unlock()
					r, derr := cl.Command("tree")
					if derr != nil {
						return nil, derr
					}
					if !r.OK {
						return nil, errors.New(r.Error)
					}
					var fresh []ctlTreeNode
					if uerr := json.Unmarshal(r.Data, &fresh); uerr != nil {
						return nil, uerr
					}
					return fresh, nil
				}
				return runInteractiveTree(nodes, st, opts.filter, highlightFn, refreshFn)
			}
			fmt.Fprintln(stdout, formatTreeHuman(nodes, st, formatOpts))
			return 0
		}
	}

	fmt.Fprintln(stdout, formatCtlResponse(sub, resp.Data, st, formatOpts))
	return exitCode
}

func buildCtlCommand(sub string, rest []string, opts ctlCLIOpts) (string, error) {
	switch sub {
	case "reload":
		if len(rest) > 1 {
			return ctl.CmdSession + " reload-prepare " + strings.Join(rest[1:], " "), nil
		}
		return ctl.CmdSession + " reload-prepare", nil
	case "quit":
		return ctl.CmdSession + " quit", nil
	case ctl.CmdSession:
		if len(rest) < 2 {
			return "", errors.New("usage: etch ctl session <reload-prepare [noquit]|reload-clear|quit [reloading]>")
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "reload-prepare", "reload-clear", "quit":
			return ctl.CmdSession + " " + op + joinTailArgs(rest[2:]), nil
		default:
			return "", fmt.Errorf("unknown session op %q (usage: etch ctl session <reload-prepare|reload-clear|quit>)", rest[1])
		}
	case "raw":
		return strings.Join(rest[1:], " "), nil
	case ctl.CmdCapabilities:
		if len(rest) > 1 {
			return "", errors.New("usage: etch ctl capabilities")
		}
		return ctl.CmdCapabilities, nil
	case ctl.CmdFocus:
		if len(rest) > 1 {
			return "", errors.New("usage: etch ctl focus")
		}
		return ctl.CmdFocus, nil
	case ctl.CmdL1:
		if len(rest) > 1 {
			return "", errors.New("usage: etch ctl l1")
		}
		return ctl.CmdL1, nil
	case ctl.CmdXray:
		if len(rest) == 1 {
			return ctl.CmdXray, nil
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "now", "last", "list", "clear", "arm":
			if len(rest) > 2 {
				return "", fmt.Errorf("usage: etch ctl xray %s", op)
			}
			return ctl.CmdXray + " " + op, nil
		case "dump":
			if len(rest) > 3 {
				return "", errors.New("usage: etch ctl xray dump [id]")
			}
			if len(rest) == 3 {
				if _, err := strconv.ParseUint(rest[2], 10, 64); err != nil {
					return "", fmt.Errorf("invalid capture id %q (usage: etch ctl xray dump [id])", rest[2])
				}
				return ctl.CmdXray + " dump " + rest[2], nil
			}
			return ctl.CmdXray + " dump", nil
		default:
			return "", fmt.Errorf("unknown xray op %q (usage: etch ctl xray [now|last|list|dump [id]|clear|arm])", rest[1])
		}
	case ctl.CmdCapture:
		if len(rest) == 1 {
			return ctl.CmdCapture + " list", nil
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "list", "snap", "exit":
			if len(rest) > 2 {
				return "", fmt.Errorf("usage: etch ctl capture %s", op)
			}
			return ctl.CmdCapture + " " + op, nil
		case "scrub":
			if len(rest) < 3 || len(rest) > 5 {
				return "", errors.New("usage: etch ctl capture scrub <id|exit> [maxItems [maxSpans]]")
			}
			if strings.EqualFold(rest[2], "exit") || strings.EqualFold(rest[2], "off") {
				return ctl.CmdCapture + " exit", nil
			}
			if _, err := strconv.ParseUint(rest[2], 10, 64); err != nil {
				return "", fmt.Errorf("invalid capture id %q", rest[2])
			}
			for _, lim := range rest[3:] {
				if _, err := strconv.Atoi(lim); err != nil {
					return "", fmt.Errorf("invalid scrub limit %q", lim)
				}
			}
			return ctl.CmdCapture + " scrub " + strings.Join(rest[2:], " "), nil
		case "export":
			if len(rest) != 3 || strings.TrimSpace(rest[2]) == "" {
				return "", errors.New("usage: etch ctl capture export <path.etch-snap>")
			}
			return ctl.CmdCapture + " export " + rest[2], nil
		default:
			return "", fmt.Errorf("unknown capture op %q (usage: etch ctl capture [list|snap|scrub|exit|export])", rest[1])
		}
	case ctl.CmdAudit:
		if len(rest) == 1 {
			return ctl.CmdAudit + " all", nil
		}
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl audit <layout|idle|parity|all>")
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "layout", "idle", "parity", "all":
			return ctl.CmdAudit + " " + op, nil
		default:
			return "", fmt.Errorf("unknown audit op %q (usage: etch ctl audit <layout|idle|parity|all>)", rest[1])
		}
	case ctl.CmdInput:
		if len(rest) == 1 {
			if opts.limitSet {
				return fmt.Sprintf("%s log --limit %d", ctl.CmdInput, opts.limit), nil
			}
			return ctl.CmdInput + " log", nil
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "click", "rclick", "dblclick", "hover", "move", "key", "scroll", "drag":
			if len(rest) < 3 {
				return "", fmt.Errorf("usage: etch ctl input %s <args...>", op)
			}
			quoted := make([]string, len(rest[2:]))
			for i, a := range rest[2:] {
				if strings.ContainsAny(a, " \t\n\r\"'") {
					quoted[i] = strconv.Quote(a)
				} else {
					quoted[i] = a
				}
			}
			return ctl.CmdInput + " " + op + " " + strings.Join(quoted, " "), nil
		case "type":
			if len(rest) < 3 {
				return "", errors.New("usage: etch ctl input type <text>")
			}
			return ctl.CmdInput + " type " + strconv.Quote(strings.Join(rest[2:], " ")), nil
		}
		argIdx := 1
		if op == "log" {
			argIdx = 2
		}
		if argIdx < len(rest) {
			if strings.EqualFold(rest[argIdx], "clear") {
				if argIdx+1 < len(rest) {
					return "", errors.New("usage: etch ctl input [log [--limit N|clear]]")
				}
				return ctl.CmdInput + " log clear", nil
			}
			if argIdx+1 < len(rest) {
				return "", errors.New("usage: etch ctl input [log [--limit N|clear]]")
			}
			n, err := strconv.Atoi(rest[argIdx])
			if err != nil || n < 0 {
				return "", fmt.Errorf("invalid input argument %q (usage: etch ctl input [log [limit|clear]])", rest[argIdx])
			}
			return fmt.Sprintf("%s log --limit %d", ctl.CmdInput, n), nil
		}
		if opts.limitSet {
			return fmt.Sprintf("%s log --limit %d", ctl.CmdInput, opts.limit), nil
		}
		return ctl.CmdInput + " log", nil
	case ctl.CmdPixel:
		if len(rest) != 3 {
			return "", errors.New("usage: etch ctl pixel <x> <y>")
		}
		if !isFiniteNumber(rest[1]) || !isFiniteNumber(rest[2]) {
			return "", fmt.Errorf("invalid coordinates %q %q (usage: etch ctl pixel <x> <y>)", rest[1], rest[2])
		}
		return fmt.Sprintf("%s %s %s", ctl.CmdPixel, rest[1], rest[2]), nil
	case ctl.CmdJank:
		if len(rest) > 1 && strings.EqualFold(rest[1], "bundle") {
			if len(rest) > 3 {
				return "", errors.New("usage: etch ctl jank bundle [limit]")
			}
			var sincePart string
			if opts.sinceSet {
				if _, err := strconv.ParseUint(opts.since, 10, 64); err != nil {
					return "", fmt.Errorf("invalid --since %q (usage: etch ctl jank bundle [--since seq] [--limit n])", opts.since)
				}
				sincePart = " --since " + opts.since
			}
			if len(rest) == 3 {
				n, err := strconv.Atoi(rest[2])
				if err != nil || n < 0 {
					return "", fmt.Errorf("invalid limit %q (usage: etch ctl jank bundle [limit])", rest[2])
				}
				return fmt.Sprintf("%s bundle%s --limit %d", ctl.CmdJank, sincePart, n), nil
			}
			if opts.limitSet {
				return fmt.Sprintf("%s bundle%s --limit %d", ctl.CmdJank, sincePart, opts.limit), nil
			}
			return ctl.CmdJank + " bundle" + sincePart, nil
		}
		return buildSeqLimitCommand(ctl.CmdJank, rest, opts)
	case "frames", "scopes", "spans":
		return buildSeqLimitCommand(sub, rest, opts)
	case "buckets":
		var sinceVal string
		if opts.sinceSet {
			if _, err := strconv.ParseInt(opts.since, 10, 64); err != nil {
				return "", fmt.Errorf("invalid --since %q (usage: etch ctl buckets [sinceSec] [--limit n])", opts.since)
			}
			sinceVal = opts.since
		}
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl buckets [sinceSec]")
		}
		if len(rest) == 2 {
			if sinceVal != "" {
				return "", errors.New("usage: etch ctl buckets [sinceSec] (cannot pass both positional sinceSec and --since)")
			}
			if _, err := strconv.ParseInt(rest[1], 10, 64); err != nil {
				return "", fmt.Errorf("invalid sinceSec %q (usage: etch ctl buckets [sinceSec])", rest[1])
			}
			sinceVal = rest[1]
		}
		cmd := "buckets"
		if sinceVal != "" {
			cmd += " " + sinceVal
		}
		if opts.limitSet {
			cmd += fmt.Sprintf(" --limit %d", opts.limit)
		}
		return cmd, nil
	case "memory":
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl memory [--gc|gc]")
		}
		if len(rest) == 2 {
			if strings.EqualFold(rest[1], "gc") || strings.EqualFold(rest[1], "--gc") {
				return "memory --gc", nil
			}
			return "", fmt.Errorf("unknown memory arg %q (usage: etch ctl memory [--gc])", rest[1])
		}
		return "memory", nil
	case ctl.CmdTasks:
		if len(rest) == 2 && strings.EqualFold(rest[1], "clear") {
			return ctl.CmdTasks + " clear", nil
		}
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl tasks [--limit N|clear]")
		}
		if len(rest) == 2 {
			n, err := strconv.Atoi(rest[1])
			if err != nil || n < 0 {
				return "", fmt.Errorf("invalid limit %q (usage: etch ctl tasks [--limit N|clear])", rest[1])
			}
			return fmt.Sprintf("%s --limit %d", ctl.CmdTasks, n), nil
		}
		if opts.limitSet {
			return fmt.Sprintf("%s --limit %d", ctl.CmdTasks, opts.limit), nil
		}
		return ctl.CmdTasks, nil
	case ctl.CmdNode:
		if len(rest) < 2 {
			return "", errors.New("usage: etch ctl node <get <id>|override [get|set <json>|clear [id]]>")
		}
		subOp := strings.ToLower(rest[1])
		switch subOp {
		case "get":
			if len(rest) != 3 {
				return "", errors.New("usage: etch ctl node get <id>")
			}
			if _, err := strconv.ParseUint(rest[2], 10, 64); err != nil {
				return "", fmt.Errorf("invalid node id %q", rest[2])
			}
			return ctl.CmdNode + " get " + rest[2], nil
		case "override":
			if len(rest) == 2 {
				return ctl.CmdNode + " override get", nil
			}
			op := strings.ToLower(rest[2])
			switch op {
			case "get":
				if len(rest) > 3 {
					return "", errors.New("usage: etch ctl node override [get|set <json>|clear [id]]")
				}
				return ctl.CmdNode + " override get", nil
			case "set":
				if len(rest) < 4 {
					return "", errors.New("usage: etch ctl node override set <json>")
				}
				compacted, err := compactJSONArg(strings.Join(rest[3:], " "))
				if err != nil {
					return "", fmt.Errorf("node override set: %w", err)
				}
				return ctl.CmdNode + " override set " + compacted, nil
			case "clear":
				if len(rest) == 3 {
					return ctl.CmdNode + " override clear", nil
				}
				if len(rest) == 4 {
					return ctl.CmdNode + " override clear " + rest[3], nil
				}
				return "", errors.New("usage: etch ctl node override clear [id]")
			default:
				return "", fmt.Errorf("unknown node override op %q (usage: etch ctl node override [get|set <json>|clear [id]])", rest[2])
			}
		default:
			return "", fmt.Errorf("unknown node op %q (usage: etch ctl node <get <id>|override ...>)", rest[1])
		}
	case ctl.CmdVault:
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl vault [list|clear]")
		}
		if len(rest) == 2 {
			op := strings.ToLower(rest[1])
			switch op {
			case "list", "clear":
				return ctl.CmdVault + " " + op, nil
			default:
				return "", fmt.Errorf("unknown vault op %q (usage: etch ctl vault [list|clear])", rest[1])
			}
		}
		return ctl.CmdVault, nil
	case ctl.CmdMount:
		if len(rest) == 1 {
			return ctl.CmdMount, nil
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "get":
			if len(rest) > 2 {
				return "", errors.New("usage: etch ctl mount [get|set <json>]")
			}
			return ctl.CmdMount + " get", nil
		case "set":
			if len(rest) < 3 {
				return "", errors.New("usage: etch ctl mount set <json>")
			}
			compacted, err := compactJSONArg(strings.Join(rest[2:], " "))
			if err != nil {
				return "", fmt.Errorf("mount set: %w", err)
			}
			return ctl.CmdMount + " set " + compacted, nil
		default:
			return "", fmt.Errorf("unknown mount op %q (usage: etch ctl mount [get|set <json>])", rest[1])
		}
	case "mask":
		if len(rest) == 1 {
			return ctl.CmdProbe + " mask get", nil
		}
		return ctl.CmdProbe + " mask " + strings.Join(rest[1:], " "), nil
	case "overlay":
		if len(rest) == 1 {
			return ctl.CmdProbe + " overlay get", nil
		}
		return ctl.CmdProbe + " overlay " + strings.Join(rest[1:], " "), nil
	case ctl.CmdProbe:
		if len(rest) == 1 {
			return ctl.CmdProbe + " status", nil
		}
		isInputs := strings.EqualFold(rest[1], "inputs")
		isCaptureDump := len(rest) >= 3 && strings.EqualFold(rest[1], "capture") && strings.EqualFold(rest[2], "dump")
		if isInputs || isCaptureDump {
			cmd := strings.Join(rest, " ")
			if opts.sinceSet {
				if _, err := strconv.ParseUint(opts.since, 10, 64); err != nil {
					return "", fmt.Errorf("invalid --since %q", opts.since)
				}
				cmd += " --since " + opts.since
			}
			if opts.limitSet {
				cmd += fmt.Sprintf(" --limit %d", opts.limit)
			}
			return cmd, nil
		}
		return strings.Join(rest, " "), nil
	case ctl.CmdCallsites:
		if len(rest) == 1 {
			return ctl.CmdCallsites + " status", nil
		}
		if len(rest) > 2 {
			return "", errors.New("usage: etch ctl callsites [on|off|status]")
		}
		op := strings.ToLower(rest[1])
		switch op {
		case "on", "off", "status":
			return ctl.CmdCallsites + " " + op, nil
		default:
			return "", fmt.Errorf("unknown callsites op %q (usage: etch ctl callsites [on|off|status])", rest[1])
		}
	case ctl.CmdWarnings:
		if len(rest) == 1 {
			return ctl.CmdWarnings, nil
		}
		if len(rest) == 2 && strings.EqualFold(rest[1], "clear") {
			return ctl.CmdWarnings + " clear", nil
		}
		return "", errors.New("usage: etch ctl warnings [clear]")
	case "trace":
		if len(rest) == 1 {
			return "trace status", nil
		}
		op := strings.ToLower(rest[1])
		if op == "replay" && len(rest) >= 3 {
			arg := strings.TrimSpace(rest[2])
			if arg != "" && !strings.HasPrefix(arg, "[") && !strings.HasPrefix(arg, "{") {
				if len(rest) > 3 {
					return "", errors.New("usage: etch ctl trace replay [<file.json>|<json>]")
				}
				raw, err := os.ReadFile(arg)
				if err != nil {
					return "", fmt.Errorf("trace replay read %s: %w", arg, err)
				}
				compacted, err := compactJSONArg(string(raw))
				if err != nil {
					return "", fmt.Errorf("trace replay %s: %w", arg, err)
				}
				return "trace replay " + compacted, nil
			}
			compacted, err := compactJSONArg(strings.Join(rest[2:], " "))
			if err != nil {
				return "", fmt.Errorf("trace replay: %w", err)
			}
			return "trace replay " + compacted, nil
		}
		return strings.Join(rest, " "), nil
	default:
		return strings.Join(rest, " "), nil
	}
}

func joinTailArgs(tail []string) string {
	if len(tail) == 0 {
		return ""
	}
	return " " + strings.Join(tail, " ")
}

func buildSeqLimitCommand(name string, rest []string, opts ctlCLIOpts) (string, error) {
	var sinceVal string
	if opts.sinceSet {
		if _, err := strconv.ParseUint(opts.since, 10, 64); err != nil {
			return "", fmt.Errorf("invalid --since %q (usage: etch ctl %s [--since seq] [--limit n])", opts.since, name)
		}
		sinceVal = opts.since
	}
	if len(rest) > 2 {
		return "", fmt.Errorf("usage: etch ctl %s [sinceSeq]", name)
	}
	if len(rest) == 2 {
		if sinceVal != "" {
			return "", fmt.Errorf("usage: etch ctl %s [sinceSeq] (cannot pass both positional sinceSeq and --since)", name)
		}
		if _, err := strconv.ParseUint(rest[1], 10, 64); err != nil {
			return "", fmt.Errorf("invalid sinceSeq %q (usage: etch ctl %s [sinceSeq])", rest[1], name)
		}
		sinceVal = rest[1]
	}
	cmd := name
	if sinceVal != "" {
		cmd += " " + sinceVal
	}
	if opts.limitSet {
		cmd += fmt.Sprintf(" --limit %d", opts.limit)
	}
	return cmd, nil
}

func writeTraceOutFile(path string, data jsontext.Value) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	pretty, err := jsontext.AppendFormat(nil, trimmed, jsontext.WithIndent("  "))
	if err != nil {
		pretty = append([]byte(nil), trimmed...)
	}
	pretty = append(pretty, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, pretty, 0o644)
}

func buildLimitCommand(name string, rest []string, opts ctlCLIOpts) (string, error) {
	if len(rest) > 2 {
		return "", fmt.Errorf("usage: etch ctl %s [limit]", name)
	}
	if len(rest) == 2 {
		n, err := strconv.Atoi(rest[1])
		if err != nil || n < 0 {
			return "", fmt.Errorf("invalid limit %q (usage: etch ctl %s [limit])", rest[1], name)
		}
		return fmt.Sprintf("%s %d", name, n), nil
	}
	if opts.limitSet {
		return fmt.Sprintf("%s %d", name, opts.limit), nil
	}
	return name, nil
}

func isFiniteNumber(s string) bool {
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func compactJSONArg(raw string) (string, error) {
	val := jsontext.Value(strings.TrimSpace(raw))
	if err := val.Compact(); err != nil {
		return "", fmt.Errorf("invalid JSON payload: %w", err)
	}
	return string(val), nil
}

func marshalJSONLine(v any) string {
	b, err := json.Marshal(v, ctl.JSONOptions(), json.Deterministic(true))
	if err != nil {
		return ""
	}
	return string(b)
}

type ctlStreamTick struct {
	Epoch   uint64            `json:"epoch"`
	LastSeq uint64            `json:"last_seq"`
	Summary ctlSummaryPayload `json:"summary"`
}

func runCtlStream(cl *ctl.Client, args []string, jsonOut bool, st term.Styler, stdout, stderr io.Writer) int {
	intervalMs := 250
	var sinceSeq uint64
	if len(args) > 0 {
		_, _ = fmt.Sscanf(args[0], "%d", &intervalMs)
	}
	if len(args) > 1 {
		_, _ = fmt.Sscanf(args[1], "%d", &sinceSeq)
	}
	if err := cl.StartStream(intervalMs, sinceSeq); err != nil {
		fmt.Fprintf(stderr, "etch ctl: stream: %v\n", err)
		return 1
	}
	for {
		resp, rerr := cl.ReadNext()
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return 0
			}
			fmt.Fprintf(stderr, "etch ctl: stream: %v\n", rerr)
			return 1
		}
		if !resp.OK {
			fmt.Fprintf(stderr, "etch ctl: %s\n", resp.Error)
			return 1
		}
		if jsonOut {
			fmt.Fprintln(stdout, string(resp.Data))
			continue
		}
		var tick ctlStreamTick
		if err := json.Unmarshal(resp.Data, &tick, ctl.JSONOptions()); err != nil {
			fmt.Fprintln(stdout, string(resp.Data))
			continue
		}
		jankStr := st.Green(fmt.Sprintf("%d", tick.Summary.JankCount))
		if tick.Summary.JankCount > 0 {
			jankStr = st.BoldRed(fmt.Sprintf("%d", tick.Summary.JankCount))
		}
		fmt.Fprintf(stdout, "%s epoch=%d seq=%d frames=%d wakeups=%d p50=%s p95=%s max=%s jank=%s\n",
			st.Dim(time.Now().Format("15:04:05")),
			tick.Epoch,
			tick.LastSeq,
			tick.Summary.TotalFrames,
			tick.Summary.Wakeups,
			term.FormatDuration(tick.Summary.TotalP50),
			colorDuration(st, tick.Summary.TotalP95, 8*time.Millisecond, 16*time.Millisecond),
			colorDuration(st, tick.Summary.TotalMax, 12*time.Millisecond, 20*time.Millisecond),
			jankStr,
		)
	}
}

type ctlDiagBundle struct {
	Status     jsontext.Value    `json:"status,omitzero"`
	Env        jsontext.Value    `json:"env,omitzero"`
	L1         jsontext.Value    `json:"l1,omitzero"`
	Audit      jsontext.Value    `json:"audit,omitzero"`
	JankBundle jsontext.Value    `json:"jank_bundle,omitzero"`
	Errors     map[string]string `json:"errors,omitempty"`
}

func runCtlSessions(args []string, jsonOut bool, st term.Styler, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: etch ctl sessions")
		return 2
	}
	sessions, err := ctl.ListSessions()
	if err != nil {
		fmt.Fprintf(stderr, "etch ctl: sessions: %v\n", err)
		return 1
	}
	if jsonOut {
		b, _ := json.Marshal(sessions)
		fmt.Fprintln(stdout, marshalJSONLine(ctl.Response{OK: true, Data: b}))
		return 0
	}
	if len(sessions) == 0 {
		fmt.Fprintln(stdout, st.Dim("(no active dev/probe sessions)"))
		return 0
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Active Etch Sessions"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d live)", len(sessions))))
	fmt.Fprintf(&b, "  %s\n", st.Gray("PID     MODE   ADDR                        CWD                                     APP"))
	for _, s := range sessions {
		mode := s.Mode
		if mode == "" {
			mode = "dev"
		}
		fmt.Fprintf(&b, "  %-6d  %-5s  %-26s  %-38s  %s\n",
			s.PID, mode,
			term.TruncateEnd(s.Addr, 26),
			term.TruncateEnd(s.CWD, 38),
			s.App,
		)
	}
	fmt.Fprintln(stdout, strings.TrimRight(b.String(), "\n"))
	return 0
}

func runCtlDiag(cl *ctl.Client, jsonOut bool, st term.Styler, opts ctlFormatOpts, stdout io.Writer) int {
	var bundle ctlDiagBundle
	succeeded := 0
	query := func(key, cmdLine string, dst *jsontext.Value) {
		resp, err := cl.Command(cmdLine)
		if err != nil {
			if bundle.Errors == nil {
				bundle.Errors = make(map[string]string)
			}
			bundle.Errors[key] = err.Error()
			return
		}
		if !resp.OK {
			if bundle.Errors == nil {
				bundle.Errors = make(map[string]string)
			}
			bundle.Errors[key] = resp.Error
			return
		}
		*dst = resp.Data
		succeeded++
	}

	query("status", "status", &bundle.Status)
	query("env", "env get", &bundle.Env)
	query("l1", ctl.CmdL1, &bundle.L1)
	query("audit", ctl.CmdAudit+" all", &bundle.Audit)
	query("jank_bundle", ctl.CmdJank+" bundle --limit 5", &bundle.JankBundle)

	if jsonOut {
		b, _ := json.Marshal(bundle, json.Deterministic(true))
		resp := ctl.Response{OK: succeeded > 0, Data: b}
		if succeeded == 0 {
			resp.Error = "diag: all sections failed"
		}
		fmt.Fprintln(stdout, marshalJSONLine(resp))
		if succeeded == 0 {
			return 1
		}
		return 0
	}

	var sections []string
	if len(bundle.Status) > 0 {
		sections = append(sections, formatCtlResponse("status", bundle.Status, st, opts))
	}
	if len(bundle.Env) > 0 {
		sections = append(sections, formatCtlResponse("env", bundle.Env, st, opts))
	}
	if len(bundle.L1) > 0 {
		sections = append(sections, formatCtlResponse(ctl.CmdL1, bundle.L1, st, opts))
	}
	if len(bundle.Audit) > 0 {
		sections = append(sections, formatCtlResponse(ctl.CmdAudit, bundle.Audit, st, opts))
	}
	if len(bundle.JankBundle) > 0 {
		sections = append(sections, formatCtlResponse(ctl.CmdJank, bundle.JankBundle, st, opts))
	}
	if len(bundle.Errors) > 0 {
		var eb strings.Builder
		eb.WriteString(st.Yellow("Unavailable sections:"))
		for k, v := range bundle.Errors {
			fmt.Fprintf(&eb, "\n  %s: %s", k, st.Dim(v))
		}
		sections = append(sections, eb.String())
	}
	if len(sections) == 0 {
		fmt.Fprintln(stdout, st.Dim("(no diagnostic sections returned)"))
		return 1
	}
	fmt.Fprintln(stdout, strings.Join(sections, "\n\n"))
	if succeeded == 0 {
		return 1
	}
	return 0
}

// ResolveAddr locates an active DevTools control socket using explicit flag,
// ETCH_DEV_CTL, local .etch-dev.addr files, or the session registry.
func ResolveAddr(flagAddr string) (string, error) {
	return resolveCtlAddr(flagAddr)
}

func resolveCtlAddr(flagAddr string) (string, error) {
	if a := strings.TrimSpace(flagAddr); a != "" {
		return a, nil
	}
	if a := ctl.EnvAddr(); a != "" {
		return a, nil
	}
	wd, wdErr := os.Getwd()
	if wdErr == nil {
		if b, rerr := os.ReadFile(filepath.Join(wd, ".etch-dev.addr")); rerr == nil {
			if a := strings.TrimSpace(string(b)); a != "" {
				return a, nil
			}
		}
	}
	if a, serr := ctl.ResolveSessionAddr(wd); serr != nil {
		return "", serr
	} else if a != "" {
		return a, nil
	}
	if b, err := os.ReadFile(filepath.Join(os.TempDir(), "etch-dev.addr")); err == nil {
		if a := strings.TrimSpace(string(b)); a != "" {
			return a, nil
		}
	}
	return "", nil
}

func printCtlUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: etch ctl [flags] <command> [args...]

Flags:
  --addr <addr>         Control server address (auto-discovers across CWDs via session registry)
  --json                Print raw JSON responses instead of colorized human output
  --no-color            Disable ANSI colors
  --limit <n>           Max recent rows for frames/jank/scopes/lists (default 20, 0=all)
  --depth <n>           Max tree depth for 'tree' (0=unlimited, auto-trims >40 nodes)
  --max-children <n>    Max siblings per node in 'tree' (0=unlimited, auto-trims >40 nodes)
  --filter <substr>     Filter 'tree' nodes by kind, text, label, role, test_id, callsite, or id
  -o, --out <file>      Write output file (used by 'screenshot' and 'trace stop')
  --timeout <dur|ms>    Override command timeout (e.g. 5s, 2000ms)
  -i, --interactive     Open interactive TUI tree navigator (TTY opt-in)
  --flat                Force static trimmed output for 'tree'

1. Session & Server:
  sessions                          List all live Etch dev/app sessions across CWDs
  ping                              Check control connection
  status                            Show probe, trigger, capture, and runtime status
  capabilities                      Show supported DevTools host capabilities & commands
  commands                          List all supported server commands
  windows [resize <w> <h> [id]]      List open Etch windows or resize one
  i18n [locale <tag|reset>]         Inspect i18n locale & catalogs or switch live locale
  diag                              Aggregate status, env, l1, audits, and recent jank in one shot
  session <reload-prepare|reload-clear|quit>
  reload [stateFile]                Shorthand for 'session reload-prepare'
  quit                              Shorthand for 'session quit'

2. UI Inspection:
  tree                              Inspect live ui.View node tree & bounds (static by default; -i for TUI)
  focus                             Inspect active text/keyboard focus & IME state
  pick <x> <y>                      Hit-pick and highlight UI element at (x, y)
  highlight <nodeID|off>            Highlight node bounds in live overlay
  node <get <id>|override [get|set <json>|clear [id]]>
  pixel <x> <y>                     Inspect L0 primitives, color, and L2 hits at pixel (x, y)
  callsites [on|off|status]         Toggle opt-in node creation source file:line attribution
  warnings [clear]                  Inspect deduplicated dev-mode warnings & hints
  tasks [--limit N|clear]           Inspect active/recent scope-bound ui.Task goroutines & leaks

3. Interactive Input & Trace:
  input <click|rclick|dblclick|hover|type|key|scroll|drag|log> ...
  click <x y|--node id|--test-id id|--text str>
  rclick <target>                   Right-click target coordinate or node
  dblclick <target>                 Double-click target coordinate or node
  hover <target>                    Move pointer to target coordinate or node
  type <text>                       Send text input to focused control
  key <combo>                       Send key/chord (e.g. Enter, primary+n, cmd+s, ctrl+shift+k)
  scroll <dx> <dy> [--at x,y|--node id|--test-id id|--text str]
  drag <x1> <y1> <x2> <y2> [--steps N]
  trace <start|stop [-o <file>]|status|replay [<file.json>|<json>]>

4. Audits:
  audit <layout|idle|parity|all>    Run layout, idle, parity, or combined audits

5. Performance & Telemetry:
  summary [reset]                   Show P50/P95/max phase breakdown
  frames [sinceSeq]                 Dump recent frame records (--limit N)
  jank [sinceSeq|bundle [limit]]    Dump jank outliers or correlated jank bundle
  scopes [sinceSeq]                 Dump scope rebuild attributions (--limit N)
  spans [sinceSeq]                  Dump probe span stats and records (--limit N)
  buckets [sinceSec]                Dump per-second aggregated buckets (--limit N)
  memory [--gc]                     Snapshot atlas/image/GPU/arena/Go heap memory
  probe <status|mask|overlay|trigger|capture|inputs|reset|release>
  overlay <off|damage|clips|rebuilds|layout|hits|all>
  mask <get|set|add|clear> <spec>   Shorthand for 'probe mask'
  stream [intervalMs] [sinceSeq]    Stream live probe telemetry ticks

6. Capture & Automation:
  screenshot [-o <png>] [--node <id>] [--pad <dip>] [--crop <x,y,w,h>] [--backend <auto|metal|vulkan|software>] [--inline]
  chain [--file <spec.json>] [--continue-on-error] [--var k=v] <step>...
  rule <add|list|get|enable|disable|rm|clear|history|test|wait> ...
  when <expr> [--post-frames <n>] [--cooldown <dur>] [--once] --do <step> [--wait [dur]]

7. Live Environment & Overrides:
  env <get|set <k> <v>|set <k=v>|reset>
  motion <get|pause|resume|scale <f>|step [ms]>
  token <list|set <k> <v>|apply <json>>
  vault [list|clear]                List or clear preserved dev StateVault entries
  mount [get|set <json>]            Inspect or configure DevTools workbench mount placement
  devparam <list|set ...>           Inspect or update registered DevParams
  raw <command...>                  Send raw line to control server
`)
}
