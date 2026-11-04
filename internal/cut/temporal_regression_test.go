package cut

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

func newCutRegressionWorkspace(t *testing.T) (context.Context, mediatools.Paths, *ffmpeg.Workspace) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set media tool paths or run scripts/dev.ps1 cut-check")
	}
	w, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return ctx, tools, w
}

func TestMatroskaCopyToMP4WithQuantizedCadence(t *testing.T) {
	ctx, tools, workspace := newCutRegressionWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=60", "-t", "4",
		"-c:v", "libaom-av1", "-cpu-used", "8", "-threads", "2", "-lag-in-frames", "0", "-g", "60", "-f", "matroska",
	}, OutputName: "quantized-cadence.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	request := Request{Path: source.OutputPath, VideoStream: 0, WholeSource: true, Settings: domain.ExportSettings{Mode: domain.StreamCopy, Container: domain.MP4}}
	plan, err := PrepareTrim(ctx, tools, request)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExportTrim(ctx, tools, plan, filepath.Join(t.TempDir(), "whole.mp4"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 1 || result.Streams[0].Codec != "av1" || absDuration(result.Duration-4*time.Second) > time.Millisecond {
		t.Fatalf("unexpected whole-source result: %+v", result)
	}

	withAudio, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-i", source.OutputPath, "-f", "lavfi", "-i", "sine=sample_rate=48000,atrim=end_sample=196608",
		"-c:v", "copy", "-c:a", "aac", "-avoid_negative_ts", "disabled", "-f", "matroska",
	}, OutputName: "quantized-cadence-with-audio.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	audioRequest := request
	audioRequest.Path = withAudio.OutputPath
	audioRequest.AudioStreams = []int{1}
	audioPlan, err := PrepareTrim(ctx, tools, audioRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err = ExportTrim(ctx, tools, audioPlan, filepath.Join(t.TempDir(), "whole-with-audio.mp4"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 2 || result.Streams[1].Codec != "aac" || result.Streams[0].Start <= result.Streams[1].Start {
		t.Fatalf("expected AAC with a preserved delayed video start: %+v", result)
	}

	request.WholeSource = false
	request.Ranges = append(testRequest(2*time.Second, 3*time.Second).Ranges, testRequest(0, time.Second).Ranges...)
	join, err := PrepareJoin(ctx, tools, request)
	if err != nil {
		t.Fatal(err)
	}
	result, err = ExportJoin(ctx, tools, join, filepath.Join(t.TempDir(), "joined.mp4"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Ranges) != 2 || result.Ranges[0].SourceStart != 2*time.Second || absDuration(result.Duration-2*time.Second) > 2*time.Millisecond {
		t.Fatalf("unexpected reordered join: %+v", result)
	}

	videoStart := audioPlan.Bounds()[0].Start
	audioRequest.WholeSource = false
	audioRequest.Ranges = append(testRequest(videoStart+2*time.Second, videoStart+3*time.Second).Ranges, testRequest(videoStart, videoStart+time.Second).Ranges...)
	audioJoin, err := PrepareJoin(ctx, tools, audioRequest)
	if err != nil {
		t.Fatal(err)
	}
	result, err = ExportJoin(ctx, tools, audioJoin, filepath.Join(t.TempDir(), "joined-with-audio.mp4"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Ranges) != 2 || result.Ranges[0].SourceStart != videoStart+2*time.Second || len(result.Streams) != 2 {
		t.Fatalf("unexpected reordered join with AAC: %+v", result)
	}
}

func TestJoinRejectsExtendedAudioTail(t *testing.T) {
	ctx, tools, w := newCutRegressionWorkspace(t)
	media, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000",
		"-t", "8", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac",
	}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	r := testRequest(0, 2*time.Second)
	r.Path, r.AudioStreams = media.OutputPath, []int{1}
	r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
	plan, err := PrepareJoin(ctx, tools, r)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	changed := false
	callback := func(status string) {
		if !strings.HasPrefix(status, "Checking") {
			return
		}
		paths, err := filepath.Glob(filepath.Join(dir, "video-editor-*", "joined.mp4"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("pending join: %v %v", paths, err)
		}
		path := paths[0]
		count := 0
		var beforeEnd time.Duration
		if err := probe.ScanPacketHashes(ctx, tools.FFprobe, path, func(p probe.Packet) error {
			if p.Stream == 1 {
				count++
				beforeEnd, _ = timestampDuration(domain.Timestamp{Ticks: *p.PTS + *p.Duration, TimeBase: domain.Rational{Numerator: 1, Denominator: 48000}})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		modified, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
			"-v", "error", "-copyts", "-i", path, "-map", "0", "-c", "copy", "-bsf:a", fmt.Sprintf("setts=duration='if(eq(N,%d),DURATION+24000,DURATION)'", count-1), "-avoid_negative_ts", "disabled",
		}, OutputName: "tail-extended.mp4"})
		if err != nil {
			t.Fatal(err)
		}
		a, b := inspectCopiedMedia(t, ctx, tools.FFprobe, path), inspectCopiedMedia(t, ctx, tools.FFprobe, modified.OutputPath)
		if len(a.Packets) != len(b.Packets) {
			t.Fatal("changed packet count")
		}
		for i := range a.Packets {
			if a.Packets[i].Hash != b.Packets[i].Hash || a.Packets[i].PTS != b.Packets[i].PTS {
				t.Fatal("changed packet payload/order/PTS")
			}
		}
		t.Logf("audio packets=%d; original end=%s; format durations before=%s after=%s", count, beforeEnd, a.Format.Duration, b.Format.Duration)
		data, err := os.ReadFile(modified.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	result, err := ExportJoin(ctx, tools, plan, filepath.Join(dir, "published.mp4"), true, callback)
	if !changed {
		t.Fatal("mutation not applied")
	}
	if err == nil {
		t.Errorf("Accepted and published final audio duration extended by 500ms: planned=%s result=%s", plan.Duration(), result.Duration)
	} else {
		t.Logf("rejected: %v", err)
	}
}

func TestAlignedMatroskaAudioExports(t *testing.T) {
	ctx, tools, w := newCutRegressionWorkspace(t)
	media, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-f", "lavfi", "-i", "sine=sample_rate=48000", "-t", "24", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac",
	}, OutputName: "aligned-source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	request := testRequest(0, 8*time.Second)
	request.Path = media.OutputPath
	request.AudioStreams = []int{1}
	request.Settings.Container = domain.MKV
	plan, err := PrepareTrim(ctx, tools, request)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExportTrim(ctx, tools, plan, filepath.Join(t.TempDir(), "trim.mkv"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("aligned MKV trim: %+v", result)
	request.Ranges = append(testRequest(8*time.Second, 16*time.Second).Ranges, testRequest(0, 8*time.Second).Ranges...)
	joined, err := PrepareJoin(ctx, tools, request)
	if err != nil {
		t.Fatal(err)
	}
	result, err = ExportJoin(ctx, tools, joined, filepath.Join(t.TempDir(), "join.mkv"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("aligned MKV join: %+v", result)
}

func TestTrimRejectsVFRPacketDisplacement(t *testing.T) {
	ctx, tools, w := newCutRegressionWorkspace(t)
	media, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-t", "8", "-vf", "select='not(eq(mod(n,3),2))'", "-fps_mode", "vfr", "-c:v", "libx264", "-g", "40", "-bf", "0", "-sc_threshold", "0", "-threads", "2",
	}, OutputName: "vfr-source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	request := testRequest(0, 2*time.Second)
	request.Path = media.OutputPath
	plan, err := PrepareTrim(ctx, tools, request)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	changed := false
	callback := func(status string) {
		if !strings.HasPrefix(status, "Checking") {
			return
		}
		paths, err := filepath.Glob(filepath.Join(dir, "video-editor-*", "trim.mp4"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("pending trim %v %v", paths, err)
		}
		path := paths[0]
		filter := "setts=pts='if(eq(N,10),PTS-1/(30*TB),PTS)':dts='if(eq(N,10),DTS-1/(30*TB),DTS)'"
		modified, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-v", "error", "-copyts", "-i", path, "-map", "0", "-c", "copy", "-bsf:v", filter, "-avoid_negative_ts", "disabled"}, OutputName: "vfr-warped.mp4"})
		if err != nil {
			t.Fatal(err)
		}
		a, b := inspectCopiedMedia(t, ctx, tools.FFprobe, path), inspectCopiedMedia(t, ctx, tools.FFprobe, modified.OutputPath)
		if len(a.Packets) != len(b.Packets) {
			t.Fatal("changed packet count")
		}
		for i := range a.Packets {
			if a.Packets[i].Hash != b.Packets[i].Hash {
				t.Fatal("changed packet payload/order")
			}
		}
		if a.Packets[10].PTS == b.Packets[10].PTS {
			t.Fatal("timestamp mutation not applied")
		}
		t.Logf("packet #10 PTS before=%s after=%s; first/last PTS before=%s/%s after=%s/%s", a.Packets[10].PTS, b.Packets[10].PTS, a.Packets[0].PTS, a.Packets[len(a.Packets)-1].PTS, b.Packets[0].PTS, b.Packets[len(b.Packets)-1].PTS)
		data, err := os.ReadFile(modified.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	result, err := ExportTrim(ctx, tools, plan, filepath.Join(dir, "published.mp4"), true, callback)
	if !changed {
		t.Fatal("mutation not applied")
	}
	if err == nil {
		t.Errorf("Published VFR output with interior frame moved by 33.333ms; duration=%s", result.Duration)
	} else {
		t.Logf("rejected: %v", err)
	}
}
