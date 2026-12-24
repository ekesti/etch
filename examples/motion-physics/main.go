package main

import (
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	m := NewModel()
	view := ui.New(func(c *ui.Ctx) {
		Root(c, m)
	})
	etch.App.WhenReady(func() {
		if _, err := etch.NewWindow(etch.WindowOptions{
			Title:     "Etch — Motion & Physics",
			Width:     860,
			Height:    620,
			MinWidth:  640,
			MinHeight: 460,
			Content:   view.Content(),
		}); err != nil {
			log.Fatal(err)
		}
	})
	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}
