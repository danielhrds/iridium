package reencode

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

func TestHybridVideoAndEditedAudio(t *testing.T) {
	ctx, tools, w := integrationWorkspace(t)
	source, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=160x96:rate=30",
		"-f", "lavfi", "-i", "aevalsrc=0.3*sin(2*PI*440*t)|0:s=48000:c=stereo",
		"-f", "lavfi", "-i", "aevalsrc=0|0.4*sin(2*PI*880*t):s=44100:c=stereo",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "libx264", "-g", "30", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "alac", "-output_ts_offset", "7",
	}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, source.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	original := hashFile(t, source.OutputPath)
	var packets []probe.Packet
	if err := probe.ScanPacketHashes(ctx, tools.FFprobe, source.OutputPath, func(p probe.Packet) error {
		if p.Stream == 0 {
			packets = append(packets, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                       string
		format                     domain.Container
		whole, mix, single, silent bool
	}{
		{name: "whole MP4 AAC", format: domain.MP4, whole: true},
		{name: "reordered MKV PCM", format: domain.MKV},
		{name: "single trim", format: domain.MP4, single: true},
		{name: "mixed imported audio", format: domain.MP4, mix: true},
		{name: "video only", format: domain.MP4, whole: true, silent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := planRequest(source.OutputPath)
			r.Settings.Mode, r.Settings.Container = domain.Hybrid, tc.format
			r.AudioStreams = []int{1, 2}
			if tc.whole {
				r.Project.Clips = r.Project.Clips[:1]
				r.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(int64(4 * time.Second))}
			}
			if tc.single {
				r.Project.Clips = r.Project.Clips[:1]
			}
			if tc.silent {
				r.AudioStreams = nil
			}
			r.Project.Clips[0].AudioGains = []domain.AudioGain{{Stream: 1, Decibels: -6}}
			r.Project.Clips[0].MutedAudio = []int{2}
			if tc.mix {
				r.Settings.Audio = domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo", Average: true}
				r.ExternalAudio = []domain.AudioSlice{{Path: source.OutputPath, Stream: 2, Track: 1, Start: 250 * time.Millisecond, End: 1250 * time.Millisecond, Position: 125 * time.Millisecond, GainDB: -3}}
			}
			profile := BuiltinProfiles()[1]
			profile.VideoEncoder = "unused"
			if tc.format == domain.MKV {
				profile.AudioEncoder = "pcm_s16le"
			}
			plan, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(plan.Timeline().FilterGraph(), "[vout]") || strings.Contains(plan.Timeline().FilterGraph(), "trim=start_pts") {
				t.Fatal("hybrid plan decodes video during audio preparation")
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "hybrid."+string(tc.format)), nil)
			if err != nil {
				t.Fatal(err)
			}
			var expected, actual []string
			for _, clip := range r.Project.Clips {
				for _, p := range packets {
					ns, e := domain.RescaleTicks(*p.PTS, *metadata.Streams[0].TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
					if e != nil {
						t.Fatal(e)
					}
					at := time.Duration(ns) - *metadata.StartTime
					if int64(at) >= clip.Range.Start.Ticks && int64(at) < clip.Range.End.Ticks {
						expected = append(expected, p.Hash)
					}
				}
			}
			if err := probe.ScanPacketHashes(ctx, tools.FFprobe, result.Path, func(p probe.Packet) error {
				if p.Stream == 0 {
					actual = append(actual, p.Hash)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatal("copied video packets changed content or order")
			}
			count := 2
			if tc.mix {
				count = 1
			}
			if tc.silent {
				count = 0
			}
			if len(result.AudioSamples) != count {
				t.Fatalf("audio stream count changed: %+v", result)
			}
			if tc.format == domain.MKV {
				data, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-i", result.Path, "-map", "0:a:0", "-f", "s16le", "pipe:1").Output()
				if err != nil {
					t.Fatal(err)
				}
				for second, gain := range []float64{math.Pow(10, -6.0/20), 1} {
					peak := 0
					for i := (second*48000 + 19200) * 4; i < (second*48000+28800)*4; i += 4 {
						value := int(int16(binary.LittleEndian.Uint16(data[i:])))
						peak = max(peak, value, -value)
					}
					if math.Abs(float64(peak)-.3*32768*gain) > 5 {
						t.Fatalf("audio gain changed in segment %d: %d", second, peak)
					}
				}
			}
		})
	}
	if original != hashFile(t, source.OutputPath) {
		t.Fatal("hybrid export changed the source")
	}
	t.Run("AV1 Matroska source", func(t *testing.T) {
		av1, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source.OutputPath, "-map", "0:v", "-map", "0:a", "-vf", "setsar=0", "-c:v", "libaom-av1", "-cpu-used", "8", "-threads", "2", "-lag-in-frames", "0", "-g", "30", "-c:a", "pcm_s16le"}, OutputName: "av1.mkv"})
		if err != nil {
			t.Fatal(err)
		}
		for _, container := range []domain.Container{domain.MKV, domain.MP4} {
			r := planRequest(av1.OutputPath)
			r.Settings.Mode, r.Settings.Container = domain.Hybrid, container
			r.Project.Clips = r.Project.Clips[:1]
			r.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: nanosecondTimestamp(int64(4 * time.Second))}
			p := BuiltinProfiles()[1]
			if container == domain.MKV {
				p.AudioEncoder = "pcm_s16le"
			}
			plan, err := Prepare(ctx, tools, r, p, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Export(ctx, plan, filepath.Join(t.TempDir(), "av1."+string(container)), nil); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("missing decode timestamps stay ineligible", func(t *testing.T) {
		mkv, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", source.OutputPath, "-map", "0", "-c:v", "copy", "-c:a", "pcm_s16le"}, OutputName: "reordered.mkv"})
		if err != nil {
			t.Fatal(err)
		}
		r := planRequest(mkv.OutputPath)
		r.Settings.Mode = domain.Hybrid
		if _, err := Prepare(ctx, tools, r, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2}); err == nil || !strings.Contains(err.Error(), "inconclusive") {
			t.Fatalf("changed conservative lossless eligibility: %v", err)
		}
	})
	t.Run("video starts after audio", func(t *testing.T) {
		delayed, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-copyts", "-start_at_zero", "-i", source.OutputPath, "-map", "0", "-c", "copy", "-bsf:v", "setts=pts=PTS+0.25/TB:dts=DTS+0.25/TB", "-avoid_negative_ts", "disabled"}, OutputName: "delayed-video.mp4"})
		if err != nil {
			t.Fatal(err)
		}
		r := planRequest(delayed.OutputPath)
		r.Settings.Mode, r.Settings.Container = domain.Hybrid, domain.MP4
		duration := nanosecondTimestamp(int64(4250 * time.Millisecond))
		r.Project.Assets[0].Duration = &duration
		r.Project.Clips = r.Project.Clips[:1]
		r.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(0), End: duration}
		p, err := Prepare(ctx, tools, r, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		out, err := Export(ctx, p, filepath.Join(t.TempDir(), "delayed.mp4"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.VideoStart != 250*time.Millisecond || out.VideoEnd != 4250*time.Millisecond {
			t.Fatalf("hybrid shifted delayed video: %+v", out)
		}
	})
	t.Run("incompatible requests", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			change func(*domain.ExportRequest, *Profile)
		}{
			{"FPS", func(r *domain.ExportRequest, p *Profile) {
				r.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
			}},
			{"maximum size", func(r *domain.ExportRequest, p *Profile) { r.Settings.MaxBytes = new(int64(20_000_000)) }},
			{"resize", func(r *domain.ExportRequest, p *Profile) { p.Resolution = Resolution{Width: 1280, Height: 720} }},
			{"audio tail", func(r *domain.ExportRequest, p *Profile) {
				r.ExternalAudio = []domain.AudioSlice{{Path: source.OutputPath, Stream: 1, End: time.Second, Position: 2 * time.Second}}
			}},
			{"unsafe video cut", func(r *domain.ExportRequest, p *Profile) {
				r.Project.Clips[0].Range.Start = nanosecondTimestamp(int64(2100 * time.Millisecond))
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := planRequest(source.OutputPath)
				r.Settings.Mode = domain.Hybrid
				p := BuiltinProfiles()[1]
				tc.change(&r, &p)
				if _, err := Prepare(ctx, tools, r, p, Resources{BufferedFrames: 128, Threads: 2}); err == nil {
					t.Fatal("accepted incompatible hybrid request")
				}
			})
		}
	})
	t.Run("cancel and collision", func(t *testing.T) {
		r := planRequest(source.OutputPath)
		r.Settings.Mode = domain.Hybrid
		p, err := Prepare(ctx, tools, r, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "cancel.mkv")
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := Export(cancelled, p, path, nil); err == nil {
			t.Fatal("cancelled hybrid export succeeded")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("cancelled export published output")
		}
		if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Export(ctx, p, path, nil); err == nil {
			t.Fatal("overwrote an existing output")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
			t.Fatal("collision changed the existing output")
		}
	})
	t.Run("reject displaced video packets", func(t *testing.T) {
		r := planRequest(source.OutputPath)
		r.Settings.Mode, r.Settings.Container = domain.Hybrid, domain.MP4
		p, err := Prepare(ctx, tools, r, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		destination := filepath.Join(dir, "rejected.mp4")
		changed := false
		_, err = Export(ctx, p, destination, func(update Update) {
			if update.Stage != "Checking copied video packets" {
				return
			}
			paths, e := filepath.Glob(filepath.Join(dir, "video-editor-*", "hybrid.mp4"))
			if e != nil || len(paths) != 1 {
				t.Fatalf("find output for mutation: %v, %v", paths, e)
			}
			modified, e := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-v", "error", "-copyts", "-i", paths[0], "-map", "0", "-c", "copy", "-bsf:v", "setts=pts=PTS+1:dts=DTS+1", "-avoid_negative_ts", "disabled"}, OutputName: "displaced.mp4"})
			if e != nil {
				t.Fatal(e)
			}
			data, e := os.ReadFile(modified.OutputPath)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(paths[0], data, 0600); e != nil {
				t.Fatal(e)
			}
			changed = true
		})
		if !changed || err == nil || !strings.Contains(err.Error(), "timing") {
			t.Fatalf("accepted changed video timing: %v", err)
		}
		if _, err := os.Stat(destination); !os.IsNotExist(err) {
			t.Fatal("published a displaced video")
		}
		paths, e := filepath.Glob(filepath.Join(dir, "video-editor-*"))
		if e != nil || len(paths) != 0 {
			t.Fatalf("hybrid left temporary files: %v, %v", paths, e)
		}
	})
}
