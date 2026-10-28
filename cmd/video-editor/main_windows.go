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
	ffprobe := flag.String("ffprobe", "", "ffprobe executable path (default: beside the executable or in PATH)")
	ffmpeg := flag.String("ffmpeg", "", "ffmpeg executable path (default: beside the executable or in PATH)")
	flag.Parse()
	if flag.NArg() > 1 {
		log.Print("usage: video-editor [-mpv DLL] [-ffprobe EXE] [-ffmpeg EXE] [video]")
		os.Exit(2)
	}
	options := desktop.VideoOptions{LibraryPath: *library, FFprobePath: *ffprobe, FFmpegPath: *ffmpeg}
	if flag.NArg() == 1 {
		options.MediaPath = flag.Arg(0)
	}
	showPreview := true
	showSource := true
	showSegments := true
	showCuts := true
	err := desktop.RunVideo(options, func(preview *desktop.Preview) {
		imgui.DockSpaceOverViewport()
		position, size := imgui.MainViewport().Pos(), imgui.MainViewport().Size()
		menuHeight := imgui.FrameHeight()
		rightHeight := size.Y - menuHeight - 40
		if imgui.BeginMainMenuBar() {
			if imgui.BeginMenu("File") {
				if imgui.MenuItemBool("Open...") {
					preview.RequestOpen()
				}
				imgui.EndMenu()
			}
			if imgui.BeginMenu("View") {
				imgui.Checkbox("Preview", &showPreview)
				imgui.Checkbox("Source", &showSource)
				imgui.Checkbox("Segments", &showSegments)
				imgui.Checkbox("Stream copy", &showCuts)
				imgui.EndMenu()
			}
			imgui.EndMainMenuBar()
		}
		if showSource {
			imgui.SetNextWindowSizeV(imgui.Vec2{X: size.X*0.32 - 15, Y: rightHeight * 0.25}, imgui.CondOnce)
			imgui.SetNextWindowPosV(imgui.Vec2{X: position.X + size.X*0.68 + 5, Y: position.Y + menuHeight + 10}, imgui.CondOnce, imgui.Vec2{})
			if imgui.BeginV("Source", &showSource, 0) {
				preview.DrawSource()
			}
			imgui.End()
		}
		if showPreview {
			imgui.SetNextWindowSizeV(imgui.Vec2{X: size.X*0.68 - 15, Y: size.Y - menuHeight - 20}, imgui.CondOnce)
			imgui.SetNextWindowPosV(imgui.Vec2{X: position.X + 10, Y: position.Y + menuHeight + 10}, imgui.CondOnce, imgui.Vec2{})
			if imgui.BeginV("Preview", &showPreview, 0) {
				preview.DrawTransport()
				preview.DrawSelection()
				preview.HandleTransportShortcuts()
				preview.Draw()
			}
			imgui.End()
		}
		if showSegments {
			imgui.SetNextWindowSizeV(imgui.Vec2{X: size.X*0.32 - 15, Y: rightHeight * 0.4}, imgui.CondOnce)
			imgui.SetNextWindowPosV(imgui.Vec2{X: position.X + size.X*0.68 + 5, Y: position.Y + menuHeight + 20 + rightHeight*0.25}, imgui.CondOnce, imgui.Vec2{})
			if imgui.BeginV("Segments", &showSegments, 0) {
				preview.DrawSegments()
			}
			imgui.End()
		}
		if showCuts {
			imgui.SetNextWindowSizeV(imgui.Vec2{X: size.X*0.32 - 15, Y: rightHeight * 0.35}, imgui.CondOnce)
			imgui.SetNextWindowPosV(imgui.Vec2{X: position.X + size.X*0.68 + 5, Y: position.Y + menuHeight + 30 + rightHeight*0.65}, imgui.CondOnce, imgui.Vec2{})
			if imgui.BeginV("Stream copy", &showCuts, 0) {
				preview.DrawCutAnalysis()
			}
			imgui.End()
		}
	})
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
