package ui

var (
	envDisabledKey  = NewEnvKey(false)
	envTextStyleKey = NewEnvKey(TextStyle{})
	envFgKey        = NewEnvKey(Color{})
)

func EnvDisabled() EnvKey[bool]       { return envDisabledKey }
func EnvTextStyle() EnvKey[TextStyle] { return envTextStyleKey }
func EnvFg() EnvKey[Color]            { return envFgKey }

// WithTextStyle provides default TextStyle fields to descendant Text and
// RichText nodes; non-zero fields override inherited EnvTextStyle fields.
func WithTextStyle(c *Ctx, style TextStyle, body func()) {
	var base TextStyle
	if c != nil && c.v != nil {
		base = c.effectiveEnvTextStyle(true)
	}
	Provide(c, envTextStyleKey, mergeTextStyleOver(base, style), body)
}

// WithFg provides a default foreground Color to descendant Text, RichText, and
// SVG nodes via EnvFg.
func WithFg(c *Ctx, col Color, body func()) {
	Provide(c, envFgKey, col, body)
}

// WithDisabled provides a default disabled state to descendant interactive
// nodes and kit controls via EnvDisabled.
func WithDisabled(c *Ctx, disabled bool, body func()) {
	Provide(c, envDisabledKey, disabled, body)
}

// MergeTextStyle overlays non-zero fields of over onto base and returns the
// combined TextStyle.
func MergeTextStyle(base, over TextStyle) TextStyle {
	return mergeTextStyleOver(base, over)
}

func mergeTextStyleOver(base, over TextStyle) TextStyle {
	out := base
	if over.Family != "" {
		out.Family = over.Family
	}
	if over.Size != 0 {
		out.Size = over.Size
	}
	if over.Weight != 0 {
		out.Weight = over.Weight
	}
	if over.Italic {
		out.Italic = true
	}
	if over.LineHeight != 0 {
		out.LineHeight = over.LineHeight
	}
	if over.LetterSpacing != 0 {
		out.LetterSpacing = over.LetterSpacing
	}
	if over.Features != "" {
		out.Features = over.Features
	}
	if over.Lang != "" {
		out.Lang = over.Lang
	}
	if over.TabSize != 0 {
		out.TabSize = over.TabSize
	}
	return out
}

func (c *Ctx) isBuiltinEnvKey(keyID uint32) bool {
	return keyID == envDisabledKey.id || keyID == envTextStyleKey.id || keyID == envFgKey.id
}
func (c *Ctx) effectiveEnvDisabled(record bool) bool {
	if c == nil || c.v == nil {
		return false
	}
	if record {
		c.recordContextRead(envDisabledKey.id)
	}
	return c.envDisabled
}
func (c *Ctx) effectiveEnvTextStyle(record bool) TextStyle {
	if c == nil || c.v == nil {
		return TextStyle{}
	}
	if record {
		c.recordContextRead(envTextStyleKey.id)
	}
	if c.hasEnvTextStyle {
		return c.envTextStyle
	}
	return TextStyle{}
}
func (c *Ctx) effectiveEnvFg(record bool) (Color, bool) {
	if c == nil || c.v == nil {
		return Color{}, false
	}
	if record {
		c.recordContextRead(envFgKey.id)
	}
	if c.hasEnvFg {
		return c.envFg, true
	}
	return Color{}, false
}
func (c *Ctx) syncEnvCache() {
	c.envDisabled = false
	c.hasEnvTextStyle, c.envTextStyle = false, TextStyle{}
	c.hasEnvFg, c.envFg = false, Color{}
	var gotDis, gotTS, gotFg bool
	for i := len(c.ctxStack) - 1; i >= 0 && !(gotDis && gotTS && gotFg); i-- {
		e := c.ctxStack[i]
		switch e.keyID {
		case envDisabledKey.id:
			if !gotDis {
				gotDis = true
				if v, ok := e.val.(bool); ok {
					c.envDisabled = v
				}
			}
		case envTextStyleKey.id:
			if !gotTS {
				gotTS = true
				if v, ok := e.val.(TextStyle); ok {
					c.envTextStyle, c.hasEnvTextStyle = v, true
				}
			}
		case envFgKey.id:
			if !gotFg {
				gotFg = true
				if v, ok := e.val.(Color); ok {
					c.envFg, c.hasEnvFg = v, true
				}
			}
		}
	}
}
