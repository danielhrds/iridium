package main

import (
	"log"
	"os"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

func main() {
	go func() {
		if err := run(); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
	app.Main()
}

func run() error {
	window := new(app.Window)
	window.Option(
		app.Title("Video Editor"),
		app.Size(unit.Dp(960), unit.Dp(640)),
		app.MinSize(unit.Dp(640), unit.Dp(360)),
	)

	theme := material.NewTheme()
	var ops op.Ops
	for {
		switch event := window.Event().(type) {
		case app.DestroyEvent:
			return event.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, event)
			paint.Fill(gtx.Ops, theme.Bg)
			layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return material.H4(theme, "Video Editor").Layout(gtx)
			})
			event.Frame(gtx.Ops)
		}
	}
}
