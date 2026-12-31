// Package ui provides Etch's declarative, retained-arena UI layer (L2).
//
// L2 is organized around a 3-tier mental model so everyday code stays compact
// while animations, scroll, and large dynamic trees remain allocation-free:
//
// Tier 1 — Everyday 90% (Primitives, Layout, Styling, State):
//   - Root construction: ui.New(root, opts...) returns a *Root whose Content() attaches directly to etch.WindowOptions or etch.FlyoutOptions.
//   - Containers & leaves: Box, Row, Col, Wrap, ZStack, Grid, Spacer, Text, Textf, Image, Texture, RichText, SVG.
//   - Lexical identity: Key(c, k, fn) for conditional/reordered siblings; For(c, items, keyFn, rowFn) and ForN(c, count, rowFn) for memoized virtualized lists.
//   - Reactive state & retained slots: Use[T](c, init...), UseState(c, v), NewState(v), UseAsync(c, key, fn, opts...);
//     State[T] (Get, Peek, Set, Update, Touch), Ref, and ScrollState are zero-value embeddable.
//   - Direct targeting: ui.Use[ui.Ref](c) or &ui.Ref{} attached via h.Ref(ref) for goroutine-safe Ref.Focus, Ref.Blur, Ref.ScrollIntoView, Ref.RequestDraw, and targeted focus queries Ref.IsFocused(c) / Ref.IsFocusVisible(c) / Ref.FocusWithin(c).
//   - Plain-value styling: immutable Size constants Auto/Hug/Fill plus Px/Pct/Flex, PadAll/PadXY/PadTRBL/PadStart/PadEnd,
//     Center/Cross/Align, Stroke/StrokeSides, NoWrap/Truncate, FontSize/Weight/TextStyle, Opacity(float32),
//     Translate/Scale/Rotate, wide-color Color (RGBA, Hex, ParseHex, DisplayP3, Oklch, Transparent), Material (MaterialNativeGlass,
//     MaterialFrosted, MaterialShader), Node.Apply for left-to-right reusable decorator composition, and GPU-animated Node.Interactive.
//   - Composable input handlers & shortcuts: OnClick, OnHover, OnKeyDown, OnPointerDown, OnPan,
//     OnWindowShortcut (logical key), and OnWindowShortcutCode (physical KeyCode).
//
// Tier 2 — Scale & Zero-Rebuild Channels (Animation, Scroll, Environment, Subtrees):
//   - Subtree boundaries: Scope(c, fn) isolates inner State updates while still accepting fresh parent props;
//     Memo[P comparable](c, props, fn) memoizes subtrees when props and inner State/Env/Focus are unchanged.
//   - Environment cascade: NewEnvKey, Provide, EnvKey.Get (built-in EnvDisabled(), EnvTextStyle(), EnvFg(),
//     WithTextStyle, WithFg, WithDisabled); c.Env(), c.TextScale(), c.HighContrast(), and c.EffectiveDir() auto-subscribe child scopes.
//   - GPU-bound zero-rebuild motion: Spring(c, target, spec, from...), Transition(c, target, spec, from...), Tween,
//     Presence, Animate (with optional selective AnimProp mask), Interactive, Border{Color: Mix(...)},
//     Shadow{Color: Mix(...)}, ShaderOpts.UniformChannels, and h.Bind().Opacity / Radius / BorderWidth / BorderOpacity /
//     ShadowOpacity / TranslateX / TranslateY / Scale / ScaleX / ScaleY / Rotate / Width / Height (with fluent .Body(...))
//     drive L1 tracks directly on the GPU without Go rebuilds.
//   - Opt-in L0 static layer caching: Node.Cache(mode...) (CacheNone, CacheLayer, CacheScaled) caches an expensive static
//     subtree into an offscreen GPU texture and composites it as a single quad across L1 translates, fades, and smooth scales.
//   - Explicit L1->L2 bridge: Channel.Observe(c) subscribes only the calling Scope to live channel values (mirroring
//     State.Get alongside Channel.Value() / State.Peek) with zero idle wakeups once settled; confine to a tiny ui.Scope
//     when Go-side layout reflow, formatted text, or procedural Canvas.Draw requires per-tick Go values.
//
// Lifetimes:
//   - Node, Channel, and Color are build-pass values backed by per-frame scratch arenas — do not store reactive Nodes/Channels/Colors across frames
//     or mutate them from background goroutines.
//   - *State[T], *Ref, and *ScrollState are zero-value embeddable persistent controllers retained across frames (goroutine-safe where documented).
//
// Tier 3 — Escape Hatches & Diagnostics:
//   - Custom containers & rendering: Custom (with CustomLayout), Node.Draw, Node.DrawOver, Shader, Node.Portal,
//     Node.Filters, Node.BackdropFilters, and Root/Ctx.Resources() resource registration
//     (RegisterMaterial, RegisterTexture, UploadImage).
//   - Dev & diagnostics: Root.Dev() (inspector, overrides, AuditParity, Diagnostics) and ui/uitest for deterministic virtual-clock testing.
package ui
