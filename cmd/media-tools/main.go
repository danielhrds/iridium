package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"video-editor/internal/mediatools"
)

func main() {
	ffmpeg := flag.String("ffmpeg", "", "FFmpeg executable path (default: beside this executable, then PATH)")
	ffprobe := flag.String("ffprobe", "", "ffprobe executable path (default: beside this executable, then PATH)")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "media-tools accepts only -ffmpeg and -ffprobe executable paths; it does not inspect media files")
		os.Exit(2)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	report, err := mediatools.Inspect(ctx, mediatools.Paths{FFmpeg: *ffmpeg, FFprobe: *ffprobe})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "write media tools report:", err)
		os.Exit(1)
	}
}
