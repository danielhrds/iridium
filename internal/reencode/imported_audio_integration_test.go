package reencode

import (
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
)

func TestExportImportedAudioWithBlackTail(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	video, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=white:size=96x64:rate=30", "-t", "4", "-c:v", "libx264", "-threads", "2",
	}, OutputName: "video.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	fullRange, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "color=white:size=96x64:rate=30,lutyuv=y=255,setparams=range=full", "-t", "4", "-c:v", "ffv1",
	}, OutputName: "full-range.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	audio, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", `aevalsrc=if(lt(t\,0.5)\,0.1\,0.4)*sin(2*PI*440*t):s=48000`, "-t", "3", "-c:a", "pcm_s16le",
	}, OutputName: "áudio teste.wav"})
	if err != nil {
		t.Fatal(err)
	}
	audio44100, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", audio.OutputPath, "-ar", "44100", "-c:a", "flac"}, OutputName: "audio-44100.flac"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		video   string
		fps     *domain.Rational
		noVideo bool
		mp4     bool
		edits   bool
	}{
		{name: "source cadence", video: video.OutputPath},
		{name: "60 fps", video: video.OutputPath, fps: &domain.Rational{Numerator: 60, Denominator: 1}},
		{name: "all black", video: video.OutputPath, noVideo: true},
		{name: "full range", video: fullRange.OutputPath},
		{name: "MP4 with AAC", video: video.OutputPath, mp4: true},
		{name: "edited fragments at 44100 Hz", video: video.OutputPath, edits: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := planRequest(tc.video)
			request.AudioStreams = nil
			request.Settings.FrameRate = tc.fps
			if tc.noVideo {
				request.Project.Clips = nil
			}
			request.ExternalAudio = []domain.AudioSlice{
				{Path: audio.OutputPath, Start: 500 * time.Millisecond, End: 3 * time.Second},
				{Path: audio.OutputPath, Position: 2500 * time.Millisecond, End: time.Second},
			}
			firstTrackSamples := int64(168000)
			if tc.edits {
				request.ExternalAudio = []domain.AudioSlice{
					{Path: audio44100.OutputPath, Track: 1, Start: 2 * time.Second, End: 3 * time.Second, Position: 1250 * time.Millisecond, GainDB: -3},
					{Path: audio.OutputPath, Track: 2, Position: 2500 * time.Millisecond, End: time.Second},
					{Path: audio44100.OutputPath, Track: 1, Start: 500 * time.Millisecond, End: time.Second, GainDB: -6},
					{Path: audio44100.OutputPath, Track: 1, Start: time.Second, End: 1500 * time.Millisecond, Position: 500 * time.Millisecond, Muted: true},
				}
				firstTrackSamples = 154350
			}
			profile := BuiltinProfiles()[1]
			profile.AudioEncoder, profile.Speed = "pcm_s16le", "ultrafast"
			tolerance := 3
			if tc.edits {
				tolerance = 20
			}
			if tc.mp4 {
				request.Settings.Container, profile.AudioEncoder = domain.MP4, "aac"
				tolerance = 450
			}
			plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
			if err != nil {
				t.Fatal(err)
			}
			output, err := Export(ctx, plan, filepath.Join(t.TempDir(), "tail."+string(request.Settings.Container)), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(output.AudioSamples) != 2 || output.AudioSamples[0] != firstTrackSamples || output.AudioSamples[1] != 168000 ||
				output.Duration < 3499*time.Millisecond || output.Duration > 3501*time.Millisecond {
				t.Fatalf("wrong output durations: %+v", output)
			}
			for _, frame := range []struct {
				at    string
				black bool
			}{{"0.5", tc.noVideo}, {"2.25", true}, {"3.4", true}} {
				data, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-ss", frame.at, "-i", output.Path, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1").Output()
				if err != nil || len(data) != 96*64*3 || frame.black && data[0] > 4 || !frame.black && data[0] < 240 {
					t.Fatalf("wrong picture at %s (black %v): %v", frame.at, frame.black, err)
				}
			}
			windows := []struct {
				track int
				at    string
				want  int
			}{{0, "0.1", 13107}, {0, "3.2", 0}, {1, "2.25", 0}, {1, "2.6", 3277}, {1, "3.2", 13107}}
			if tc.edits {
				windows[0].want = 6569
				windows = append(windows, struct {
					track int
					at    string
					want  int
				}{0, "0.6", 0}, struct {
					track int
					at    string
					want  int
				}{0, "1.1", 0}, struct {
					track int
					at    string
					want  int
				}{0, "1.4", 9279}, struct {
					track int
					at    string
					want  int
				}{0, "2.4", 0})
			}
			for _, window := range windows {
				data, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-ss", window.at, "-i", output.Path, "-t", "0.05", "-map", fmt.Sprintf("0:a:%d", window.track), "-f", "s16le", "pipe:1").Output()
				if err != nil || len(data) == 0 {
					t.Fatalf("decode audio: %v", err)
				}
				var peak int
				for i := 0; i+1 < len(data); i += 2 {
					value := int(int16(binary.LittleEndian.Uint16(data[i:])))
					peak = max(peak, value, -value)
				}
				if peak < window.want-tolerance || peak > window.want+tolerance {
					t.Fatalf("track %d at %s: peak %d, want %d", window.track, window.at, peak, window.want)
				}
			}
		})
	}
}
