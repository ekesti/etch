package main

import (
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/ui"
)

func Root(c *ui.Ctx) {
	count := ui.UseState(c, 0)
	bg, fg, muted, accent := ui.Hex(0xF8FAFC), ui.Hex(0x0F172A), ui.Hex(0x64748B), ui.Hex(0x4F46E5)
	if c.Env().Dark {
		bg, fg, muted, accent = ui.Hex(0x0F172A), ui.Hex(0xF8FAFC), ui.Hex(0x94A3B8), ui.Hex(0x6366F1)
	}
	ui.Col(c).Fill().Center().Bg(bg).PadAll(24).Gap(12).Body(func() {
		ui.Text(c, "Hello, Etch").FontSize(28).Weight(700).Fg(fg).TestID("title")
		ui.Text(c, "Pure Go native desktop UI.").FontSize(14).Fg(muted).TestID("greeting")
		ui.Scope(c, func(c *ui.Ctx) {
			n := count.Get(c)
			ui.Col(c).Center().Gap(12).Body(func() {
				ui.Textf(c, "Clicks: %d", n).FontSize(18).Weight(600).Fg(fg).TestID("count")
				control.Button(c, func() {
					count.Update(func(n int) int { return n + 1 })
				}, control.ButtonOpts{Label: "Click me", TestID: "increment-btn"}).
					PadXY(18, 10).Bg(accent).Radius(8).Center().Body(func() {
					ui.Text(c, "Click me").FontSize(14).Weight(600).Fg(ui.Hex(0xFFFFFF))
				})
			})
		})
	})
}
