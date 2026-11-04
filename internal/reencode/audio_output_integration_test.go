package reencode

import (
	"encoding/binary"
	"math"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
)

func TestAudioOutputRouting(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	source, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=white:size=96x64:rate=30",
		"-f", "lavfi", "-i", "aevalsrc=0.1|0:s=44100:c=stereo",
		"-f", "lavfi", "-i", "aevalsrc=0|0.2:s=48000:c=stereo",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "libx264", "-threads", "2", "-c:a", "pcm_s16le", "-output_ts_offset", "7",
	}, OutputName: "source.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	external, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "aevalsrc=0.3|0:s=12345:c=stereo", "-t", "3", "-c:a", "pcm_s16le",
	}, OutputName: "external.wav"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                  string
		output                domain.AudioOutput
		aac, limited, onlyMic bool
	}{
		{name: "separate"},
		{name: "sum", output: domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}},
		{name: "average", output: domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo", Average: true}},
		{name: "mono selected microphone", output: domain.AudioOutput{Mix: true, SampleRate: 44100, Layout: "mono"}, onlyMic: true},
		{name: "AAC resamples unsupported input rate", output: domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}, aac: true},
		{name: "size limited mix", output: domain.AudioOutput{Mix: true, SampleRate: 48000, Layout: "stereo"}, aac: true, limited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := planRequest(source.OutputPath)
			r.AudioStreams = []int{1, 2}
			r.Project.Clips[0].AudioGains = []domain.AudioGain{{Stream: 1, Decibels: -6}}
			r.Project.Clips[0].MutedAudio = []int{2}
			r.Settings.Audio = tc.output
			r.ExternalAudio = []domain.AudioSlice{
				{Path: external.OutputPath, Track: 1, Start: time.Second, End: 1500 * time.Millisecond, Position: 250030 * time.Microsecond, GainDB: -3},
				{Path: external.OutputPath, Track: 1, End: 500 * time.Millisecond, Position: 2250 * time.Millisecond, GainDB: -3},
			}
			if tc.onlyMic {
				r.AudioStreams = []int{2}
				r.ExternalAudio = nil
			}
			profile := BuiltinProfiles()[1]
			profile.AudioEncoder, profile.Speed = "pcm_s16le", "ultrafast"
			if tc.aac {
				profile.AudioEncoder = "aac"
				r.Settings.Container = domain.MP4
			}
			if tc.limited {
				r.Settings.MaxBytes = new(int64(200_000))
			}
			plan, err := Prepare(ctx, tools, r, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			if tc.output.Mix {
				streams := plan.Streams()
				if len(streams) != 2 || streams[1].SampleRate != tc.output.SampleRate || streams[1].Layout != tc.output.Layout {
					t.Fatalf("wrong mixed stream: %+v", streams)
				}
				budget, err := plan.SizeBudget(2_000_000)
				if err != nil {
					t.Fatal(err)
				}
				seconds := 2.75
				if tc.onlyMic {
					seconds = 2
				}
				want := int64(math.Ceil(seconds * float64(tc.output.SampleRate) * float64(tc.output.Channels()) * 2))
				if tc.aac {
					want = int64(math.Ceil(seconds * float64(profile.AudioKbps) * 125))
				}
				if budget.AudioBytes != want {
					t.Fatalf("audio budget %d, want %d", budget.AudioBytes, want)
				}
			}
			result, err := Export(ctx, plan, filepath.Join(t.TempDir(), "export."+string(r.Settings.Container)), nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.limited && result.Bytes > *r.Settings.MaxBytes {
				t.Fatal("mixed output exceeded the maximum size")
			}
			if !tc.output.Mix {
				if len(result.AudioSamples) != 3 || result.AudioSamples[0] != 121275 || result.AudioSamples[1] != 132000 || result.AudioSamples[2] != 33949 {
					t.Fatalf("separate formats changed: %+v", result)
				}
				return
			}
			wantSamples := int64(132000)
			if tc.onlyMic {
				wantSamples = 88200
			}
			if len(result.AudioSamples) != 1 || result.AudioSamples[0] != wantSamples {
				t.Fatalf("mixed duration changed: %+v", result)
			}
			if tc.aac {
				return
			}
			data, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-i", result.Path, "-map", "0:a:0", "-f", "s16le", "pipe:1").Output()
			if err != nil {
				t.Fatal(err)
			}
			windows := []struct{ at, left, right float64 }{
				{.1, .1 * math.Pow(10, -6.0/20), 0},
				{.5, .1*math.Pow(10, -6.0/20) + .3*math.Pow(10, -3.0/20), 0},
				{.9, .1 * math.Pow(10, -6.0/20), 0},
				{1.5, .1, .2},
				{2.1, 0, 0},
				{2.5, .3 * math.Pow(10, -3.0/20), 0},
			}
			channels := tc.output.Channels()
			if tc.onlyMic {
				windows = []struct{ at, left, right float64 }{{.5, 0, 0}, {1.5, .2 / math.Sqrt2, 0}}
			}
			if !tc.onlyMic {
				for sample := 11995; sample < 12007; sample++ {
					want := .1 * math.Pow(10, -6.0/20)
					if sample >= 12001 {
						want += .3 * math.Pow(10, -3.0/20)
					}
					if tc.output.Average {
						want /= 3
					}
					got := int16(binary.LittleEndian.Uint16(data[sample*channels*2:]))
					if math.Abs(float64(got)-want*32768) > 8 {
						t.Fatalf("imported audio moved at output sample %d: %d, want %.1f", sample, got, want*32768)
					}
				}
			}
			for _, w := range windows {
				for c := 0; c < channels; c++ {
					want := w.left
					if c == 1 {
						want = w.right
					}
					if tc.output.Average {
						want /= 3
					}
					first := int(w.at * float64(tc.output.SampleRate))
					for sample := first; sample < first+100; sample++ {
						index := (sample*channels + c) * 2
						if index+2 > len(data) {
							t.Fatal("mixed output truncated")
						}
						got := int16(binary.LittleEndian.Uint16(data[index:]))
						if math.Abs(float64(got)-want*32768) > 8 {
							t.Fatalf("at %.2fs channel %d: %d, want %.1f", w.at, c, got, want*32768)
						}
					}
				}
			}
			t.Logf("%+v: %d samples, %d bytes", tc.output, result.AudioSamples[0], result.Bytes)
		})
	}
}
