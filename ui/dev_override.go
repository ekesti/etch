package ui

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const (
	ovOrigW uint8 = 1 << iota
	ovOrigH
	ovOrigPad
	ovOrigGap
	ovOrigBg
	ovOrigOp
	ovOrigRadius
	ovOrigHidden
)

type devNodeOverride struct {
	node       liveNode
	patch      ctl.NodeOverridePatch
	origMask   uint8
	rebuilt    bool
	origW      Size
	origH      Size
	origPad    Edge
	origGapRow float32
	origGapCol float32
	origHasBg  bool
	origBg     [4]float32
	origHasOp  bool
	origOp     float32
	origRadii  [4]float32
	origHidden bool
}

func (v *Root) refreshOverriddenOrigs(id NodeID, ov *devNodeOverride) {
	if ov == nil || !v.isLive(ov.node) {
		return
	}
	st, vis, hdr := v.sty(id), v.vis(id), v.hdr(id)
	p := ov.patch
	if p.W != nil {
		ov.origW = st.W
		ov.origMask |= ovOrigW
	}
	if p.H != nil {
		ov.origH = st.H
		ov.origMask |= ovOrigH
	}
	if p.Pad != nil {
		ov.origPad = st.Pad
		ov.origMask |= ovOrigPad
	}
	if p.Gap != nil {
		ov.origGapRow, ov.origGapCol = st.GapRow, st.GapCol
		ov.origMask |= ovOrigGap
	}
	if p.Bg != nil {
		ov.origHasBg, ov.origBg = vis.HasBg, vis.BgRGBA
		ov.origMask |= ovOrigBg
	}
	if p.Opacity != nil {
		ov.origHasOp, ov.origOp = vis.HasOpacity, vis.Opacity
		ov.origMask |= ovOrigOp
	}
	if p.Radius != nil {
		ov.origRadii = vis.Radii
		ov.origMask |= ovOrigRadius
	}
	if p.Hidden != nil {
		ov.origHidden = hdr.Flags&nodeFlagHidden != 0
		ov.origMask |= ovOrigHidden
	}
	ov.rebuilt = false
}

func (v *Root) applyOverrideToNode(id NodeID, ov *devNodeOverride) {
	if ov == nil || !v.isLive(ov.node) {
		return
	}
	st, vis, hdr := v.sty(id), v.vis(id), v.hdr(id)
	p := ov.patch
	if p.W != nil {
		if ov.origMask&ovOrigW == 0 {
			ov.origW = st.W
			ov.origMask |= ovOrigW
		}
		st.W = Px(max(*p.W, 0))
	}
	if p.H != nil {
		if ov.origMask&ovOrigH == 0 {
			ov.origH = st.H
			ov.origMask |= ovOrigH
		}
		st.H = Px(max(*p.H, 0))
	}
	if p.Pad != nil {
		if ov.origMask&ovOrigPad == 0 {
			ov.origPad = st.Pad
			ov.origMask |= ovOrigPad
		}
		st.Pad = Edge{Top: (*p.Pad)[0], Right: (*p.Pad)[1], Bottom: (*p.Pad)[2], Left: (*p.Pad)[3]}
	}
	if p.Gap != nil {
		if ov.origMask&ovOrigGap == 0 {
			ov.origGapRow, ov.origGapCol = st.GapRow, st.GapCol
			ov.origMask |= ovOrigGap
		}
		st.GapRow = *p.Gap
		st.GapCol = *p.Gap
	}
	if p.Bg != nil {
		if ov.origMask&ovOrigBg == 0 {
			ov.origHasBg, ov.origBg = vis.HasBg, vis.BgRGBA
			ov.origMask |= ovOrigBg
		}
		if col, ok := ParseHex(*p.Bg); ok {
			vis.BgRGBA = col.Premul()
			vis.HasBg = true
		}
	}
	if p.Opacity != nil {
		if ov.origMask&ovOrigOp == 0 {
			ov.origHasOp, ov.origOp = vis.HasOpacity, vis.Opacity
			ov.origMask |= ovOrigOp
		}
		vis.Opacity = clamp01(*p.Opacity)
		vis.HasOpacity = true
	}
	if p.Radius != nil {
		if ov.origMask&ovOrigRadius == 0 {
			ov.origRadii = vis.Radii
			ov.origMask |= ovOrigRadius
		}
		r := max(*p.Radius, 0)
		vis.Radii = [4]float32{r, r, r, r}
	}
	if p.Hidden != nil {
		if ov.origMask&ovOrigHidden == 0 {
			ov.origHidden = hdr.Flags&nodeFlagHidden != 0
			ov.origMask |= ovOrigHidden
		}
		if *p.Hidden {
			hdr.Flags |= nodeFlagHidden
		} else {
			hdr.Flags &^= nodeFlagHidden
		}
		if len(v.portals) > 0 {
			v.portalStackDirty = true
		}
	}
}

func (v *Root) restoreOverrideToNode(id NodeID, ov *devNodeOverride) {
	if ov == nil || !v.isLive(ov.node) || ov.rebuilt {
		return
	}
	st, vis, hdr := v.sty(id), v.vis(id), v.hdr(id)
	if ov.origMask&ovOrigW != 0 {
		st.W = ov.origW
	}
	if ov.origMask&ovOrigH != 0 {
		st.H = ov.origH
	}
	if ov.origMask&ovOrigPad != 0 {
		st.Pad = ov.origPad
	}
	if ov.origMask&ovOrigGap != 0 {
		st.GapRow, st.GapCol = ov.origGapRow, ov.origGapCol
	}
	if ov.origMask&ovOrigBg != 0 {
		vis.HasBg, vis.BgRGBA = ov.origHasBg, ov.origBg
	}
	if ov.origMask&ovOrigOp != 0 {
		vis.HasOpacity, vis.Opacity = ov.origHasOp, ov.origOp
	}
	if ov.origMask&ovOrigRadius != 0 {
		vis.Radii = ov.origRadii
	}
	if ov.origMask&ovOrigHidden != 0 {
		if ov.origHidden {
			hdr.Flags |= nodeFlagHidden
		} else {
			hdr.Flags &^= nodeFlagHidden
		}
		if len(v.portals) > 0 {
			v.portalStackDirty = true
		}
	}
}

func (v *Root) deleteNodeOverride(id NodeID) {
	if v == nil || v.dev == nil || !v.dev.hasOverrides.Load() {
		return
	}
	v.dev.mu.Lock()
	delete(v.dev.overrides, id)
	v.dev.hasOverrides.Store(len(v.dev.overrides) > 0)
	v.dev.mu.Unlock()
}

func (v *Root) markNodeOverrideRebuilt(id NodeID) {
	if v == nil || v.dev == nil || !v.dev.hasOverrides.Load() {
		return
	}
	v.dev.mu.Lock()
	if ov := v.dev.overrides[id]; ov != nil && ov.node == v.liveHandle(id) {
		ov.rebuilt = true
	}
	v.dev.mu.Unlock()
}

func (v *Root) applyDevOverridesBeforeLayout() {
	if v == nil || v.dev == nil || !v.dev.hasOverrides.Load() {
		return
	}
	v.dev.mu.Lock()
	for id, ov := range v.dev.overrides {
		if ov != nil && v.isLive(ov.node) {
			if ov.rebuilt {
				v.refreshOverriddenOrigs(id, ov)
			}
			v.applyOverrideToNode(id, ov)
		} else {
			delete(v.dev.overrides, id)
		}
	}
	v.dev.hasOverrides.Store(len(v.dev.overrides) > 0)
	v.dev.mu.Unlock()
}

// SetNodeOverride applies a non-destructive transient layout/visual override onto nodeID.
func (dv DevRoot) setNodeOverride(id NodeID, patch ctl.NodeOverridePatch) error {
	v := dv.v
	if v == nil || !v.nodeAlive(id) {
		return fmt.Errorf("node #%d not found", id)
	}
	if patch.Bg != nil {
		if _, ok := ParseHex(*patch.Bg); !ok {
			return fmt.Errorf("invalid hex color %q", *patch.Bg)
		}
	}
	if v.dev == nil {
		v.attachDev()
	}
	target := v.liveHandle(id)
	patch.NodeID = uint64(id)
	v.dev.mu.Lock()
	if v.dev.overrides == nil {
		v.dev.overrides = make(map[NodeID]*devNodeOverride, 8)
	}
	ov := v.dev.overrides[id]
	if ov == nil || ov.node != target {
		ov = &devNodeOverride{node: target, patch: patch}
		v.dev.overrides[id] = ov
	} else {
		if ov.rebuilt {
			v.refreshOverriddenOrigs(id, ov)
		}
		if patch.Bg != nil {
			ov.patch.Bg = patch.Bg
		}
		if patch.Opacity != nil {
			ov.patch.Opacity = patch.Opacity
		}
		if patch.Pad != nil {
			ov.patch.Pad = patch.Pad
		}
		if patch.Gap != nil {
			ov.patch.Gap = patch.Gap
		}
		if patch.W != nil {
			ov.patch.W = patch.W
		}
		if patch.H != nil {
			ov.patch.H = patch.H
		}
		if patch.Radius != nil {
			ov.patch.Radius = patch.Radius
		}
		if patch.Hidden != nil {
			ov.patch.Hidden = patch.Hidden
		}
	}
	v.applyOverrideToNode(id, ov)
	v.dev.hasOverrides.Store(true)
	v.dev.mu.Unlock()

	v.markNodeDirty(id, nodeDirtyLayout|nodeDirtySubtreeEmit)
	v.rebuildFrame()
	return nil
}

// ClearNodeOverride reverts any transient override on nodeID.
func (dv DevRoot) ClearNodeOverride(id NodeID) {
	v := dv.v
	if v == nil || v.dev == nil || !v.dev.hasOverrides.Load() {
		return
	}
	v.dev.mu.Lock()
	ov := v.dev.overrides[id]
	if ov == nil {
		v.dev.mu.Unlock()
		return
	}
	live := v.isLive(ov.node)
	if live {
		v.restoreOverrideToNode(id, ov)
	}
	delete(v.dev.overrides, id)
	v.dev.hasOverrides.Store(len(v.dev.overrides) > 0)
	v.dev.mu.Unlock()

	if live {
		v.markNodeDirty(id, nodeDirtyLayout|nodeDirtySubtreeEmit)
	}
	v.rebuildFrame()
}

// ClearAllOverrides reverts all transient node overrides on View.
func (dv DevRoot) ClearAllOverrides() {
	v := dv.v
	if v == nil || v.dev == nil || !v.dev.hasOverrides.Load() {
		return
	}
	var dirtyBuf [8]NodeID
	dirty := dirtyBuf[:0]
	v.dev.mu.Lock()
	if len(v.dev.overrides) == 0 {
		v.dev.hasOverrides.Store(false)
		v.dev.mu.Unlock()
		return
	}
	for id, ov := range v.dev.overrides {
		if ov != nil && v.isLive(ov.node) {
			v.restoreOverrideToNode(id, ov)
			dirty = append(dirty, id)
		}
	}
	clear(v.dev.overrides)
	v.dev.hasOverrides.Store(false)
	v.dev.mu.Unlock()

	for _, id := range dirty {
		v.markNodeDirty(id, nodeDirtyLayout|nodeDirtySubtreeEmit)
	}
	v.rebuildFrame()
}

func (dv DevRoot) overridesResult(filterID uint64) ctl.NodeOverrideResult {
	res := ctl.NodeOverrideResult{Active: []ctl.NodeOverridePatch{}}
	if dv.v != nil && dv.v.dev != nil && dv.v.dev.hasOverrides.Load() {
		dv.v.dev.mu.Lock()
		for _, ov := range dv.v.dev.overrides {
			if ov != nil && dv.v.isLive(ov.node) && (filterID == 0 || ov.patch.NodeID == filterID) {
				res.Active = append(res.Active, ov.patch)
			}
		}
		dv.v.dev.mu.Unlock()
	}
	return res
}

func (v *Root) handleCtlNode(args []string, rawArgs string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("usage: node <get <id>|focus <id>|override [get [id]|set <json>|clear [id]]|reset <id>|clear>")
	}
	parseNodeID := func(raw string) (uint64, error) {
		id, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("invalid node id %q: %w", raw, err)
		}
		return id, nil
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "get", "inspect":
		if len(args) < 2 {
			return nil, errors.New("usage: node get <id>")
		}
		id, err := parseNodeID(args[1])
		if err != nil {
			return nil, err
		}
		return v.runOnViewThread(func() (any, error) {
			nid := NodeID(id)
			if !v.nodeAlive(nid) {
				return nil, fmt.Errorf("node #%d not found", id)
			}
			return v.buildDevNodeInfo(nid), nil
		})
	case "focus":
		if len(args) < 2 {
			return nil, errors.New("usage: node focus <id>")
		}
		id, err := parseNodeID(args[1])
		if err != nil {
			return nil, err
		}
		return v.runOnViewThread(func() (any, error) {
			nid := NodeID(id)
			if nid == 0 {
				v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
				v.rebuildFrame()
				return v.Dev().focusState(), nil
			}
			if !v.nodeAlive(nid) {
				return nil, fmt.Errorf("node #%d not found", id)
			}
			if !v.isNodeFocusable(nid) {
				return nil, fmt.Errorf("node #%d is not focusable", id)
			}
			v.setFocusedNode(nid, FocusOpts{}, true)
			v.rebuildFrame()
			return v.Dev().focusState(), nil
		})
	case "clear":
		return v.runOnViewThread(func() (any, error) {
			v.Dev().ClearAllOverrides()
			return v.Dev().overridesResult(0), nil
		})
	case "reset":
		if len(args) < 2 {
			return nil, errors.New("usage: node reset <id>")
		}
		id, err := parseNodeID(args[1])
		if err != nil {
			return nil, err
		}
		return v.runOnViewThread(func() (any, error) {
			v.Dev().ClearNodeOverride(NodeID(id))
			return v.Dev().overridesResult(0), nil
		})
	case "override":
		rest := stripFirstToken(rawArgs)
		if rest == "" {
			return v.runOnViewThread(func() (any, error) {
				return v.Dev().overridesResult(0), nil
			})
		}
		var payload string
		if strings.HasPrefix(rest, "{") {
			payload = rest
		} else {
			op := strings.ToLower(args[1])
			switch op {
			case "get":
				if len(args) > 3 {
					return nil, errors.New("usage: node override get [id]")
				}
				var filterID uint64
				if len(args) == 3 {
					var err error
					if filterID, err = parseNodeID(args[2]); err != nil {
						return nil, err
					}
				}
				return v.runOnViewThread(func() (any, error) {
					return v.Dev().overridesResult(filterID), nil
				})
			case "clear":
				if len(args) > 3 {
					return nil, errors.New("usage: node override clear [id]")
				}
				if len(args) == 3 {
					id, err := parseNodeID(args[2])
					if err != nil {
						return nil, err
					}
					return v.runOnViewThread(func() (any, error) {
						v.Dev().ClearNodeOverride(NodeID(id))
						return v.Dev().overridesResult(0), nil
					})
				}
				return v.runOnViewThread(func() (any, error) {
					v.Dev().ClearAllOverrides()
					return v.Dev().overridesResult(0), nil
				})
			case "set":
				payload = stripFirstToken(rest)
				if payload == "" {
					return nil, errors.New("usage: node override set <json>")
				}
			default:
				return nil, fmt.Errorf("unknown node override op %q (usage: node override [get [id]|set <json>|clear [id]])", args[1])
			}
		}
		var patch ctl.NodeOverridePatch
		if err := json.Unmarshal([]byte(payload), &patch); err != nil {
			return nil, fmt.Errorf("invalid override json: %w", err)
		}
		if patch.NodeID == 0 {
			return nil, errors.New("override requires node_id")
		}
		return v.runOnViewThread(func() (any, error) {
			if err := v.Dev().setNodeOverride(NodeID(patch.NodeID), patch); err != nil {
				return nil, err
			}
			return v.Dev().overridesResult(0), nil
		})
	default:
		return nil, fmt.Errorf("unknown node subcommand %q", sub)
	}
}

func stripFirstToken(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		return strings.TrimSpace(s[idx+1:])
	}
	return ""
}
