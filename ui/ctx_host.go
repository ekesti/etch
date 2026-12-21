package ui

import (
	"cmp"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/os/host"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/menu"
)

// EnvPreferences holds desktop accessibility and motion preferences exposed on Env.
type EnvPreferences struct {
	ReduceMotion       bool
	ReduceTransparency bool
	HighContrast       bool
	TextScale          float64
}

// TitleBar describes the window titlebar and traffic-light/control insets in DIPs.
type TitleBar struct{ Height, Left, Right, Bottom int }

// Env captures the active reactive window and desktop environment state for a View.
type Env struct {
	Dark              bool
	Preferences       EnvPreferences
	Locale            string
	RightToLeft       bool
	UIFont            string
	Active            bool
	Focused           bool
	Occluded          bool
	AccessibilityOn   bool
	HideWindowButtons bool
	WideGamut         bool
	Scale             float64
	RefreshPeriod     time.Duration
	ContentCorners    float64
	ShowsMaterial     bool
	TitleBar          TitleBar
}

// Env returns the active OS input/environment state for this View's surface
// and subscribes the active child scope to environment changes.
func (c *Ctx) Env() Env {
	if c != nil && c.v != nil && c.v.surf != nil {
		c.subscribeAllEnv()
		e := c.v.surf.Env()
		return Env{
			Dark: e.Dark,
			Preferences: EnvPreferences{
				ReduceMotion:       e.Preferences.ReduceMotion,
				ReduceTransparency: e.Preferences.ReduceTransparency,
				HighContrast:       e.Preferences.HighContrast,
				TextScale:          e.Preferences.TextScale,
			},
			Locale:            e.Locale,
			RightToLeft:       e.RightToLeft,
			UIFont:            e.UIFont,
			Active:            e.Active,
			Focused:           e.Focused,
			Occluded:          e.Occluded,
			AccessibilityOn:   e.AccessibilityOn,
			HideWindowButtons: e.HideWindowButtons,
			WideGamut:         e.WideGamut,
			Scale:             e.Scale,
			RefreshPeriod:     e.RefreshPeriod,
			ContentCorners:    e.ContentCorners,
			ShowsMaterial:     e.ShowsMaterial,
			TitleBar:          TitleBar{Height: e.TitleBar.Height, Left: e.TitleBar.Left, Right: e.TitleBar.Right, Bottom: e.TitleBar.Bottom},
		}
	}
	return Env{}
}

// TextSystem returns the shared text.System owned by c's View.
func (c *Ctx) TextSystem() *text.System {
	if c != nil && c.v != nil {
		return c.v.textSys
	}
	return nil
}

// PopupMenu presents m as a native context menu at surface DIP coordinates (x, y).
func (c *Ctx) PopupMenu(m *menu.Menu, x, y float64) bool {
	if c == nil || c.v == nil || c.v.surf == nil || m == nil || host.PopupMenuForSurface == nil {
		return false
	}
	return host.PopupMenuForSurface(c.v.surf.HostSurface(), m, x, y, c.v.Post)
}

// CanShowDefinition reports whether the underlying surface can present a
// native dictionary Look Up popover.
func (c *Ctx) CanShowDefinition() bool {
	return c != nil && c.v != nil && c.v.surf != nil && c.v.surf.CanShowDefinition()
}

// ShowDefinition presents the OS Look Up definition popover for word at
// surface DIP coordinates (x, y) styled with style.
func (c *Ctx) ShowDefinition(word string, x, y float64, style text.Style) bool {
	if c == nil || c.v == nil || c.v.surf == nil {
		return false
	}
	return c.v.surf.ShowDefinition(word, x, y, style.Family, float64(style.Size), style.Weight, style.Italic)
}

func (c *Ctx) Viewport() geom.RectF {
	if c == nil || c.v == nil || c.v.surf == nil {
		return geom.RectF{}
	}
	if c.curScope != 0 && int(c.curScope) < len(c.v.scopes) {
		ss := &c.v.scopes[c.curScope]
		ss.readsViewport = true
		if ss.vpScopeIdx == 0 {
			c.v.viewportScopes = append(c.v.viewportScopes, c.curScope)
			ss.vpScopeIdx = int32(len(c.v.viewportScopes))
		}
	}
	return c.v.surf.DIPViewport()
}

func (c *Ctx) Scale() float32 {
	if c == nil || c.v == nil || c.v.surf == nil {
		return 1
	}
	if c.curScope != 0 && int(c.curScope) < len(c.v.scopes) {
		ss := &c.v.scopes[c.curScope]
		ss.readsScale = true
		if ss.scaleScopeIdx == 0 {
			c.v.scaleScopes = append(c.v.scaleScopes, c.curScope)
			ss.scaleScopeIdx = int32(len(c.v.scaleScopes))
		}
	}
	return cmp.Or(max(c.v.surf.Scale(), 0), 1)
}

func (c *Ctx) subscribeAllEnv() {
	c.subscribeEnvMask(^osinput.EnvMask(0))
}

func (c *Ctx) subscribeEnvMask(mask osinput.EnvMask) {
	if c == nil || c.v == nil || c.curScope == 0 || int(c.curScope) >= len(c.v.scopes) || mask == 0 {
		return
	}
	ss := &c.v.scopes[c.curScope]
	ss.readsEnvMask |= uint32(mask)
	if ss.envScopeIdx == 0 {
		c.v.envScopes = append(c.v.envScopes, c.curScope)
		ss.envScopeIdx = int32(len(c.v.envScopes))
	}
}

func (v *Root) notifyEnvScopes(mask osinput.EnvMask) bool {
	if v == nil || mask == 0 || len(v.envScopes) == 0 {
		return false
	}
	m := uint32(mask)
	dirty := false
	kept := v.envScopes[:0]
	for _, sc := range v.envScopes {
		if int(sc) < len(v.scopes) && v.scopes[sc].alive && v.scopes[sc].readsEnvMask != 0 {
			if v.scopes[sc].readsEnvMask&m != 0 {
				v.markScopeDirtyFlag(sc)
				dirty = true
			}
			kept = append(kept, sc)
			v.scopes[sc].envScopeIdx = int32(len(kept))
		} else if int(sc) < len(v.scopes) {
			v.scopes[sc].envScopeIdx = 0
		}
	}
	v.envScopes = kept
	return dirty
}

func (c *Ctx) TextScale() float32 {
	if c == nil || c.v == nil {
		return 1
	}
	c.subscribeEnvMask(osinput.EnvPreferences)
	return c.v.textScale()
}

func (c *Ctx) HighContrast() bool {
	if c == nil || c.v == nil || c.v.surf == nil {
		return false
	}
	c.subscribeEnvMask(osinput.EnvPreferences)
	return c.v.surf.Env().Preferences.HighContrast
}

// EffectiveDir returns the resolved inline layout direction (DirLTR or DirRTL) at
// the current build position, honoring the nearest enclosing Node.Dir override and
// falling back to c.Env().RightToLeft. Subscribes the active Scope/Memo to ancestor
// Node.Dir changes and surface RightToLeft environment updates.
func (c *Ctx) EffectiveDir() Dir {
	if c == nil || c.v == nil {
		return DirLTR
	}
	c.subscribeEnvMask(osinput.EnvRightToLeft)
	c.v.recordDirRead(c.curScope)
	return c.v.effectiveDir(c.curParent)
}

func (v *Root) recordDirRead(scID scopeID) {
	for cur := scID; cur >= 2 && int(cur) < len(v.scopes); cur = v.scopes[cur].parent {
		ss := &v.scopes[cur]
		if ss.readsDir {
			return
		}
		ss.readsDir = true
		ss.inheritedDir = v.effectiveDir(ss.node)
	}
}

func (v *Root) dirChangedForScope(ss *scopeSlot) bool {
	return ss.readsDir && v.effectiveDir(ss.node) != ss.inheritedDir
}

func (v *Root) filterDirtyScopes(ids []scopeID, pred func(*scopeSlot) bool, idxOf func(*scopeSlot) *int32) []scopeID {
	kept := ids[:0]
	for _, sc := range ids {
		if int(sc) < len(v.scopes) && v.scopes[sc].alive && pred(&v.scopes[sc]) {
			v.markScopeDirtyFlag(sc)
			kept = append(kept, sc)
			*idxOf(&v.scopes[sc]) = int32(len(kept))
		} else if int(sc) < len(v.scopes) {
			*idxOf(&v.scopes[sc]) = 0
		}
	}
	return kept
}

func (v *Root) notifyViewportAndScaleScopes() {
	if v == nil || v.surf == nil {
		return
	}
	if vp := v.surf.DIPViewport(); vp != v.lastResizeVP {
		v.lastResizeVP, v.viewportResized = vp, true
		v.viewportScopes = v.filterDirtyScopes(v.viewportScopes,
			func(s *scopeSlot) bool { return s.readsViewport },
			func(s *scopeSlot) *int32 { return &s.vpScopeIdx })
		v.markLayoutDirty()
		if len(v.dirtyScopes) > 0 {
			v.markBuildDirty()
		}
	}
	if sc := v.surf.Scale(); sc != v.lastResizeScale {
		v.lastResizeScale = sc
		v.scaleScopes = v.filterDirtyScopes(v.scaleScopes,
			func(s *scopeSlot) bool { return s.readsScale },
			func(s *scopeSlot) *int32 { return &s.scaleScopeIdx })
		v.notifyEnvScopes(osinput.EnvScale)
		v.markLayoutDirty()
		if len(v.dirtyScopes) > 0 {
			v.markBuildDirty()
		}
	}
}
