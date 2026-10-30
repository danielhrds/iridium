package main

import (
	"flag"
	"log"
	"os"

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
	if err := desktop.RunVideo(options, func(preview *desktop.Preview) { preview.DrawEditor() }); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
