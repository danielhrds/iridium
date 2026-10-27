package main

import (
	"flag"
	"log"
	"os"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/desktop"
)

func main() {
	library := flag.String("mpv", "", "libmpv DLL path (default: beside the executable)")
	flag.Parse()
	if flag.NArg() > 1 {
		log.Print("usage: video-editor [-mpv DLL] [video]")
		os.Exit(2)
	}
	options := desktop.VideoOptions{LibraryPath: *library}
	if flag.NArg() == 1 {
		options.MediaPath = flag.Arg(0)
	}
	showPreview := true
	err := desktop.RunVideo(options, func(preview *desktop.Preview) {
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
				preview.Draw()
			}
			imgui.End()
		}
	})
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
