package main

import (
	"log"
	"os"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/desktop"
)

func main() {
	showPreview := true
	err := desktop.Run(func() {
		imgui.DockSpaceOverViewport()
		if imgui.BeginMainMenuBar() {
			if imgui.BeginMenu("View") {
				imgui.Checkbox("Preview", &showPreview)
				imgui.EndMenu()
			}
			imgui.EndMainMenuBar()
		}
		if showPreview {
			imgui.SetNextWindowSizeV(imgui.Vec2{X: 620, Y: 400}, imgui.CondOnce)
			if imgui.BeginV("Preview", &showPreview, 0) {
				imgui.TextUnformatted("Video Editor")
			}
			imgui.End()
		}
	})
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
