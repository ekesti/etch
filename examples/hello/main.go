package main

import (
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("Hello Etch")
	view := ui.New(Root)

	etch.App.WhenReady(func() {
		if _, err := etch.NewWindow(etch.WindowOptions{
			Title:           "Hello Etch",
			Width:           420,
			Height:          280,
			BackgroundColor: "light-dark(#f8fafc, #0f172a)",
			Content:         view.Content(),
		}); err != nil {
			log.Fatal(err)
		}
	})
	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}
