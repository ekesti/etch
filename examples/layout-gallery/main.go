package main

import (
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("Etch Layout Gallery")
	view := ui.New(Root)

	etch.App.WhenReady(func() {
		if _, err := etch.NewWindow(etch.WindowOptions{
			Title:           "Etch Layout Gallery",
			Width:           920,
			Height:          720,
			MinWidth:        360,
			MinHeight:       420,
			BackgroundColor: "light-dark(#f8fafc, #0b1120)",
			Content:         view.Content(),
		}); err != nil {
			log.Fatal(err)
		}
	})
	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}
