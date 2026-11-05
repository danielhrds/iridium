package main

import (
	"flag"
	"log"
	"os"

	"video-editor/internal/desktop"
	"video-editor/internal/exportqueue"
	"video-editor/internal/preferences"
	"video-editor/internal/sendto"
)

func main() {
	library := flag.String("mpv", "", "libmpv DLL path (default: beside the executable)")
	ffprobe := flag.String("ffprobe", "", "ffprobe executable path (default: beside the executable or in PATH)")
	ffmpeg := flag.String("ffmpeg", "", "ffmpeg executable path (default: beside the executable or in PATH)")
	thumbnailCache := flag.Int("thumbnail-cache", desktop.DefaultThumbnailCacheCapacity, "number of timeline thumbnails retained in memory (32–512)")
	shortcut := flag.String(sendto.FlagName, "", "Windows Send To shortcut")
	flag.Parse()
	if *shortcut == "" && flag.NArg() > 1 {
		log.Print("usage: video-editor [options] [video]")
		os.Exit(2)
	}
	options := desktop.VideoOptions{LibraryPath: *library, FFprobePath: *ffprobe, FFmpegPath: *ffmpeg, ThumbnailCacheCapacity: *thumbnailCache}
	queuePath, err := exportqueue.DefaultStorePath()
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	options.QueuePath = queuePath
	options.PreferencesPath, err = preferences.DefaultPath()
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	if *shortcut != "" {
		options.MediaPath, options.StartupProfile, err = sendto.ParseLaunch(*shortcut, flag.Args())
		if err != nil {
			options.StartupNotice = err.Error()
		}
	} else if flag.NArg() == 1 {
		options.MediaPath = flag.Arg(0)
	}
	if err := desktop.RunVideo(options, func(preview *desktop.Preview) { preview.DrawEditor() }); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
