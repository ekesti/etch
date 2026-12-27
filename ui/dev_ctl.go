package ui

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func (v *Root) ctlTargetID() int {
	if v == nil || v.surf == nil {
		return 0
	}
	return v.surf.WindowID()
}

func (v *Root) attachDevControl() {
	if v == nil || v.dev == nil || v.detached.Load() || v.opts.DisableDevControl || ctl.Active() == nil {
		return
	}
	d := v.dev
	d.mu.Lock()
	if d.ctlAttached.Load() {
		d.mu.Unlock()
		return
	}
	d.ctlAttached.Store(true)
	d.mu.Unlock()

	if v.surf != nil {
		v.surf.SetCtlRunner(v.runOnViewThread)
		v.surf.AttachDevControl()
	}

	unsubs := []func(){
		ctl.RegisterTargetCommand(v.ctlTargetID, "tree", func(_ []string) (any, error) {
			return v.runOnViewThread(func() (any, error) {
				return v.Dev().TreeSnapshot(), nil
			})
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, "pick", func(args []string) (any, error) {
			if len(args) < 2 {
				return nil, errors.New("usage: pick <x> <y>")
			}
			x, err := strconv.ParseFloat(args[0], 32)
			if err != nil {
				return nil, fmt.Errorf("invalid x %q: %w", args[0], err)
			}
			y, err := strconv.ParseFloat(args[1], 32)
			if err != nil {
				return nil, fmt.Errorf("invalid y %q: %w", args[1], err)
			}
			return v.runOnViewThread(func() (any, error) {
				id, ok := v.Dev().Pick(float32(x), float32(y))
				var info *DevNodeInfo
				if ok {
					inf := v.buildDevNodeInfo(id)
					info = &inf
				}
				return map[string]any{"hit": ok, "node_id": id, "node": info}, nil
			})
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, ctl.CmdAudit, func(args []string) (any, error) {
			sub := "all"
			if len(args) > 0 {
				sub = strings.ToLower(args[0])
			}
			runParity := func() (ctl.AuditParityResult, error) {
				type snapOut struct {
					hasSnap bool
					snap    rt.SurfaceParitySnapshot
					swErr   error
				}
				raw, err := v.runOnViewThread(func() (any, error) {
					var out snapOut
					if v.surf != nil {
						out.snap = v.surf.SnapshotForParityAudit()
						out.hasSnap = true
						if out.snap.Backend == "software" || out.snap.Backend == "none" || out.snap.Backend == "" {
							out.swErr = v.Dev().AuditParity(2)
						}
					} else {
						out.swErr = v.Dev().AuditParity(2)
					}
					return out, nil
				})
				if err != nil {
					return ctl.AuditParityResult{}, err
				}
				so := raw.(snapOut)
				var res ctl.AuditParityResult
				if so.hasSnap {
					res = so.snap.Run()
				} else {
					res = ctl.AuditParityResult{OK: so.swErr == nil, Backend: "software"}
				}
				if so.swErr != nil {
					res.OK = false
					if res.Note != "" {
						res.Note += "; " + so.swErr.Error()
					} else {
						res.Note = so.swErr.Error()
					}
				}
				return res, nil
			}
			switch sub {
			case "layout":
				return v.runOnViewThread(func() (any, error) {
					return v.Dev().auditLayout(), nil
				})
			case "idle":
				return v.runOnViewThread(func() (any, error) {
					return v.Dev().auditIdle(), nil
				})
			case "parity":
				return runParity()
			case "all":
				raw, err := v.runOnViewThread(func() (any, error) {
					l := v.Dev().auditLayout()
					id := v.Dev().auditIdle()
					return ctl.AuditAllResult{Layout: &l, Idle: &id}, nil
				})
				if err != nil {
					return nil, err
				}
				all := raw.(ctl.AuditAllResult)
				if p, perr := runParity(); perr == nil {
					all.Parity = &p
				}
				return all, nil
			default:
				return nil, fmt.Errorf("unknown audit subcommand %q (usage: audit <layout|idle|parity|all>)", sub)
			}
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, ctl.CmdTasks, func(args []string) (any, error) {
			if len(args) > 0 && strings.EqualFold(args[0], "clear") {
				return v.runOnViewThread(func() (any, error) {
					v.Dev().ClearTaskHistory()
					return v.Dev().tasksSnapshot(0), nil
				})
			}
			fs := flag.NewFlagSet("tasks", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			limit := fs.Int("limit", 0, "")
			if err := fs.Parse(args); err != nil {
				return nil, err
			}
			if fs.NArg() > 0 {
				n, err := strconv.Atoi(fs.Arg(0))
				if err != nil {
					return nil, fmt.Errorf("invalid tasks arg %q", fs.Arg(0))
				}
				*limit = n
			}
			if *limit < 0 {
				return nil, fmt.Errorf("invalid --limit %d", *limit)
			}
			return v.runOnViewThread(func() (any, error) {
				return v.Dev().tasksSnapshot(*limit), nil
			})
		}),
		ctl.RegisterTargetRawCommand(v.ctlTargetID, ctl.CmdNode, func(args []string, rawArgs string) (any, error) {
			return v.handleCtlNode(args, rawArgs)
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, ctl.CmdCallsites, func(args []string) (any, error) {
			op := "status"
			if len(args) > 0 {
				op = strings.ToLower(args[0])
			}
			return v.runOnViewThread(func() (any, error) {
				switch op {
				case "on", "enable", "true", "1":
					v.Dev().SetCallsites(true)
				case "off", "disable", "false", "0":
					v.Dev().SetCallsites(false)
				case "status", "get":
				default:
					return nil, fmt.Errorf("unknown callsites op %q (usage: callsites [on|off|status])", op)
				}
				return map[string]bool{"enabled": v.Dev().CallsitesEnabled()}, nil
			})
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, ctl.CmdWarnings, func(args []string) (any, error) {
			if len(args) > 0 && strings.EqualFold(args[0], "clear") {
				return v.runOnViewThread(func() (any, error) {
					v.Dev().ClearDiagnostics()
					return v.Dev().warningsSnapshot(), nil
				})
			}
			return v.runOnViewThread(func() (any, error) {
				return v.Dev().warningsSnapshot(), nil
			})
		}),
		ctl.RegisterTargetCommand(v.ctlTargetID, ctl.CmdFocus, func(_ []string) (any, error) {
			return v.runOnViewThread(func() (any, error) {
				return v.Dev().focusState(), nil
			})
		}),
		ctl.RegisterTargetRawCommand(v.ctlTargetID, ctl.CmdInput, func(args []string, rawArgs string) (any, error) {
			return v.handleCtlInput(args, rawArgs)
		}),
		ctl.RegisterTargetArenaStatsLookup(v.ctlTargetID, func() (uint32, uint32, uint32, uint64, bool) {
			type arenaRes struct {
				nodeCap, nodeLive, textCap uint32
				bytes                      uint64
				ok                         bool
			}
			out, err := v.runOnViewThread(func() (any, error) {
				st := v.Dev().arenaStats()
				return arenaRes{
					nodeCap:  uint32(len(v.headers.pages) * arenaPageSize),
					nodeLive: uint32(max(st.LiveNodes, 0)),
					textCap:  uint32(v.textPool.n),
					bytes:    uint64(max(st.TotalBytes, 0)),
					ok:       true,
				}, nil
			})
			if err != nil {
				return 0, 0, 0, 0, false
			}
			res, _ := out.(arenaRes)
			return res.nodeCap, res.nodeLive, res.textCap, res.bytes, res.ok
		}),
		ctl.RegisterTargetScopeMetaLookup(v.ctlTargetID, func(scID uint32) (ctl.ScopeMeta, bool) {
			if scID == 0 || v.dev == nil {
				return ctl.ScopeMeta{}, false
			}
			v.dev.scopeMetaMu.RLock()
			meta, ok := v.dev.scopeMeta[scopeID(scID)]
			v.dev.scopeMetaMu.RUnlock()
			if ok {
				return meta, true
			}
			if scID == 1 {
				return ctl.ScopeMeta{ScopeID: 1, Label: "root"}, true
			}
			return ctl.ScopeMeta{}, false
		}),
	}

	d.mu.Lock()
	if v.detached.Load() {
		d.mu.Unlock()
		for _, fn := range unsubs {
			fn()
		}
		return
	}
	d.unsubs = append(d.unsubs, unsubs...)
	d.mu.Unlock()
}

func (v *Root) detachDev() {
	if v == nil || v.dev == nil {
		return
	}
	d := v.dev
	d.mu.Lock()
	unsubs := append([]func(){}, d.unsubs...)
	d.unsubs = nil
	d.ctlAttached.Store(false)
	d.overrides = nil
	d.hasOverrides.Store(false)
	clear(d.scopeRebuildsMap)
	clear(d.scopeTriggers)
	clear(d.drivenStreaks)
	d.mu.Unlock()
	d.scopeMetaMu.Lock()
	clear(d.scopeMeta)
	d.scopeMetaMu.Unlock()
	d.hasScopeData.Store(false)
	for _, fn := range unsubs {
		if fn != nil {
			fn()
		}
	}
	if v.surf != nil {
		v.surf.DetachDev()
		v.surf.SetCtlRunner(nil)
	}
}

func (v *Root) runOnViewThread(fn func() (any, error)) (any, error) {
	if v == nil || v.detached.Load() {
		return nil, errors.New("ui: view detached")
	}
	if v.surf == nil || !v.surf.HasConn() {
		if v.dev != nil {
			v.dev.headlessCtlMu.Lock()
			defer v.dev.headlessCtlMu.Unlock()
		}
		if v.detached.Load() {
			return nil, errors.New("ui: view detached")
		}
		return fn()
	}
	type res struct {
		v   any
		err error
	}
	ch := make(chan res, 1)
	v.surf.Post(func() {
		if v.detached.Load() {
			ch <- res{err: errors.New("ui: view detached")}
			return
		}
		out, err := fn()
		ch <- res{v: out, err: err}
	})
	select {
	case out := <-ch:
		return out.v, out.err
	case <-time.After(1500 * time.Millisecond):
		return nil, errors.New("ui: view thread request timed out")
	}
}

func toCtlRect(r geom.RectF) ctl.Rect {
	return ctl.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(r.H)}
}

// FocusState returns detailed focus & IME state for `etch ctl focus`.
func (dv DevRoot) focusState() ctl.FocusStateResult {
	v := dv.v
	if v == nil || v.detached.Load() {
		return ctl.FocusStateResult{}
	}
	var routerFocused uint64
	if v.surf != nil && v.surf.Router() != nil {
		routerFocused = v.surf.Router().Focused()
	}
	fid := v.focusedID()
	out := ctl.FocusStateResult{
		FocusedNodeID: uint64(fid),
		RouterFocused: routerFocused,
		IMEActive:     v.imeActive,
	}
	if fid != 0 {
		info := v.buildDevNodeInfo(fid)
		out.TestID = info.TestID
		out.Label = info.Label
		out.Kind = info.Kind
		out.Role = info.RoleName
		r := toCtlRect(info.Bounds)
		sb := toCtlRect(info.ScreenBounds)
		out.Bounds = &r
		out.ScreenBounds = &sb
		if ti, ok := v.textInputs[fid]; ok && ti.Client != nil {
			out.TextEditing = true
		}
	}
	return out
}

func (v *Root) handleCtlInput(args []string, rawArgs string) (any, error) {
	if v == nil || v.detached.Load() {
		return nil, errors.New("input: view detached")
	}
	focusEnsured := false
	ensureFocus := func() {
		if focusEnsured {
			return
		}
		focusEnsured = true
		ctl.EnsureInputFocus(v.ctlTargetID())
	}
	return ctl.ExecuteInputCommand(args, rawArgs, ctl.InputExecDeps{
		Dispatch: func(ev input.SurfaceEvent) (input.EventOutcome, error) {
			ensureFocus()
			started := time.Now()
			outAny, err := v.runOnViewThread(func() (any, error) {
				o := v.dispatchEvent(ev)
				v.wakeSurface()
				return o, nil
			})
			if err != nil {
				return input.OutcomeIgnored, err
			}
			out, _ := outAny.(input.EventOutcome)
			dur := time.Since(started)
			// rt.Surface.HandleEvent already records pointer/scroll/KeyPressed into probe.Default();
			// record TextInput and KeyReleased too so `ctl input log` captures every injected action.
			if rec := probe.Default(); rec != nil && rec.Has(probe.MaskInput) {
				if ev.Kind == input.TextInput || ev.Kind == input.KeyReleased {
					rec.RecordInput(probe.InputRecord{
						Timestamp: ev.Timestamp,
						Duration:  dur,
						Kind:      uint8(ev.Kind),
						Outcome:   uint8(out),
						X:         float32(ev.X),
						Y:         float32(ev.Y),
					})
				}
			}
			if srv := ctl.Active(); srv != nil {
				srv.RecordInjectedInput(ev, out, dur)
			}
			return out, nil
		},
		Nodes: func() ([]ctl.NodeTargetCandidate, error) {
			res, err := v.runOnViewThread(func() (any, error) {
				snap := v.Dev().TreeSnapshot()
				out := make([]ctl.NodeTargetCandidate, len(snap))
				for i, n := range snap {
					out[i] = ctl.NodeTargetCandidate{
						ID:           uint64(n.ID),
						Kind:         n.Kind,
						Bounds:       toCtlRect(n.Bounds),
						ScreenBounds: toCtlRect(n.ScreenBounds),
						VisibleRect:  toCtlRect(n.VisibleRect),
						Visible:      n.Visible,
						Disabled:     n.Disabled,
						Text:         n.Text,
						TestID:       n.TestID,
						Label:        n.Label,
					}
				}
				return out, nil
			})
			if err != nil {
				return nil, err
			}
			return res.([]ctl.NodeTargetCandidate), nil
		},
		Viewport: func() (float64, float64) {
			res, err := v.runOnViewThread(func() (any, error) {
				if v.surf == nil {
					return [2]float64{}, nil
				}
				vp := v.surf.DIPViewport()
				return [2]float64{vp.W, vp.H}, nil
			})
			if err != nil {
				return 0, 0
			}
			sz := res.([2]float64)
			return sz[0], sz[1]
		},
		TryMenuShortcut: func(k input.Key, mods input.Modifiers, roles bool) bool {
			ensureFocus()
			return ctl.TryRegisteredMenuShortcut(k, mods, roles)
		},
		HandleLog: func(logArgs []string, _ string) (any, error) {
			if srv := ctl.Active(); srv != nil {
				return srv.HandleInputLog(logArgs)
			}
			limit, clearLog, err := ctl.ParseInputLogArgs(logArgs)
			if err != nil {
				return nil, err
			}
			if clearLog {
				return ctl.ExplainInputResult{Events: []ctl.InputEventRecord{}}, nil
			}
			return ctl.BuildExplainInputResult(probe.Default(), 0, limit), nil
		},
	})
}
