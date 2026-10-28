package cut

import (
	"context"
	"errors"
	"math"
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

func TestJoinExportIntegration(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set media tool paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	w, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	video, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-t", "8", "-an", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2"}, OutputName: "source espaço 試験 '&.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	generateAudio := func(seconds, name string) ffmpeg.Result {
		t.Helper()
		r, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-i", video.OutputPath, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", seconds, "-c:v", "copy", "-c:a", "aac"}, OutputName: name})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	audio := generateAudio("8", "two-audio.mp4")
	for _, source := range []struct {
		name, path string
		audio      []int
	}{{"video", video.OutputPath, nil}, {"audio", audio.OutputPath, []int{1, 2}}} {
		original := hashMedia(t, source.path)
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			for _, reversed := range []bool{false, true} {
				t.Run(source.name+"-"+string(container)+"-reverse-"+map[bool]string{false: "no", true: "yes"}[reversed], func(t *testing.T) {
					r := testRequest(0, 2*time.Second)
					r.Path, r.AudioStreams, r.Settings.Container = source.path, source.audio, container
					r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
					if reversed {
						r.Ranges[0], r.Ranges[1] = r.Ranges[1], r.Ranges[0]
					}
					if source.name == "audio" && container == domain.MKV {
						if _, err := PrepareJoin(ctx, tools, r); err == nil || !strings.Contains(err.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
							t.Fatalf("partial audio packet boundary was not rejected for MKV: %v", err)
						}
						return
					}
					plan, err := PrepareJoin(ctx, tools, r)
					if err != nil {
						t.Fatal(err)
					}
					if plan.Count() != 2 || len(plan.Ranges()) != 2 || plan.Ranges()[0].SourceStart != time.Duration(r.Ranges[0].Start.Ticks) {
						t.Fatal("output order changed")
					}
					if len(source.audio) > 0 && !plan.Adjusted {
						t.Fatal("whole audio packet adjustments were hidden")
					}
					destination := filepath.Join(t.TempDir(), "joined espaço 試験."+string(container))
					if plan.Adjusted {
						if _, err := ExportJoin(ctx, tools, plan, destination, false, nil); err == nil {
							t.Fatal("unaccepted join adjustments exported")
						}
					}
					result, err := ExportJoin(ctx, tools, plan, destination, true, nil)
					if err != nil {
						t.Fatal(err)
					}
					if result.Path != destination || len(result.Ranges) != 2 || len(result.Streams) != 1+len(source.audio) || absDuration(result.Duration-plan.Duration()) > 5*time.Millisecond {
						t.Fatalf("unexpected joined result: %+v; plan duration=%s", result, plan.Duration())
					}
					if _, err := ExportJoin(ctx, tools, plan, destination, true, nil); err == nil {
						t.Fatal("existing output overwritten")
					}
					t.Logf("planned duration=%s actual=%s ranges=%+v", plan.Duration(), result.Duration, result.Ranges)
				})
			}
		}
		if hashMedia(t, source.path) != original {
			t.Fatal("source was modified")
		}
	}
	t.Run("adjacent-audio", func(t *testing.T) {
		r := testRequest(0, 2*time.Second)
		r.Path = audio.OutputPath
		r.AudioStreams = []int{1, 2}
		r.Ranges = append(r.Ranges, testRequest(2*time.Second, 4*time.Second).Ranges...)
		plan, err := PrepareJoin(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.parts) != 1 || plan.Count() != 2 {
			t.Fatal("adjacent forward ranges were not coalesced")
		}
		result, err := ExportJoin(ctx, tools, plan, filepath.Join(t.TempDir(), "adjacent.mp4"), true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if absDuration(result.Duration-4*time.Second) > 30*time.Millisecond {
			t.Fatalf("adjacent packets were duplicated: %+v", result)
		}
	})
	t.Run("partial-AAC-end-duration", func(t *testing.T) {
		partial := generateAudio("6", "partial-audio.mp4")
		r := testRequest(0, 2*time.Second)
		r.Path = partial.OutputPath
		r.AudioStreams = []int{1, 2}
		r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
		for _, container := range []domain.Container{domain.MP4, domain.MKV} {
			r.Settings.Container = container
			if container == domain.MKV {
				if _, err := PrepareJoin(ctx, tools, r); err == nil || !strings.Contains(err.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
					t.Fatalf("partial AAC audio boundary was not rejected for MKV: %v", err)
				}
				continue
			}
			plan, err := PrepareJoin(ctx, tools, r)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "partial."+string(container))
			_, err = ExportJoin(ctx, tools, plan, out, true, nil)
			if container == domain.MP4 {
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	for _, kind := range []string{"cancel", "collision", "source-change", "corrupt-output", "corrupt-span"} {
		t.Run(kind, func(t *testing.T) {
			r := testRequest(0, 2*time.Second)
			r.Path = video.OutputPath
			r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
			plan, err := PrepareJoin(ctx, tools, r)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			out := filepath.Join(dir, "protected.mp4")
			child, stop := context.WithCancel(ctx)
			defer stop()
			info, err := os.Stat(video.OutputPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Chtimes(video.OutputPath, info.ModTime(), info.ModTime()); err != nil {
					t.Error(err)
				}
			}()
			callback := func(status string) {
				if status == "Joining kept ranges without re-encoding..." {
					switch kind {
					case "cancel":
						stop()
					case "source-change":
						if err := os.Chtimes(video.OutputPath, info.ModTime(), info.ModTime().Add(time.Second)); err != nil {
							t.Fatal(err)
						}
					case "corrupt-span":
						paths, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "range-000.mp4"))
						if len(paths) != 1 {
							t.Fatal(paths)
						}
						if err := os.WriteFile(paths[0], []byte("corrupt span"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				if status == "Checking joined packets and playback..." {
					switch kind {
					case "collision":
						if err := os.WriteFile(out, []byte("keep existing"), 0600); err != nil {
							t.Fatal(err)
						}
					case "corrupt-output":
						paths, _ := filepath.Glob(filepath.Join(dir, "video-editor-*", "joined.mp4"))
						if len(paths) != 1 {
							t.Fatal(paths)
						}
						if err := os.WriteFile(paths[0], []byte("corrupt joined output"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if _, err := ExportJoin(child, tools, plan, out, true, callback); err == nil {
				t.Fatal("unsafe join succeeded")
			}
			if kind == "collision" {
				data, err := os.ReadFile(out)
				if err != nil || string(data) != "keep existing" {
					t.Fatal("existing destination changed")
				}
			} else if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("failed join published output")
			}
			if paths, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(paths) != 0 {
				t.Fatalf("temporary files leaked: %v", paths)
			}
		})
	}
	r := testRequest(0, 2*time.Second)
	r.Path = video.OutputPath
	r.Ranges = append(r.Ranges, testRequest(4200*time.Millisecond, 6*time.Second).Ranges...)
	_, err = PrepareJoin(ctx, tools, r)
	var boundary *VideoBoundaryError
	if !errors.As(err, &boundary) || boundary.Index != 1 {
		t.Fatalf("unsafe second range lost its index: %v", err)
	}
}

func TestJoinRealAV1(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_CUT_OBS")
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if path == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set OBS AV1 fixture and media tool paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	metadata, err := probe.Read(ctx, tools.FFprobe, path)
	if err != nil {
		t.Fatal(err)
	}
	video := -1
	var base domain.Rational
	for _, s := range metadata.Streams {
		if s.Video != nil && !s.Video.AttachedPicture {
			video = s.Index
			base = *s.TimeBase
			break
		}
	}
	if video < 0 {
		t.Fatal("fixture has no video")
	}
	var keys []time.Duration
	origin := time.Duration(0)
	if metadata.StartTime != nil {
		origin = *metadata.StartTime
	}
	err = probe.ScanPackets(ctx, tools.FFprobe, path, func(p probe.Packet) error {
		if p.Stream == video && p.PTS != nil && strings.Contains(p.Flags, "K") && len(keys) < 4 {
			at, err := timestampDuration(domain.Timestamp{Ticks: *p.PTS, TimeBase: base})
			if err != nil {
				return err
			}
			keys = append(keys, at-origin)
		}
		return nil
	})
	if err != nil || len(keys) < 4 {
		t.Fatalf("cannot obtain AV1 boundaries: %v %v", keys, err)
	}
	original := hashMedia(t, path)
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		r := testRequest(keys[2], keys[3])
		r.Path = path
		r.VideoStream = video
		r.Settings.Container = container
		r.Ranges = append(r.Ranges, testRequest(keys[0], keys[1]).Ranges...)
		plan, err := PrepareJoin(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		result, err := ExportJoin(ctx, tools, plan, filepath.Join(t.TempDir(), "obs."+string(container)), true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Ranges) != 2 || result.Ranges[0].SourceStart != keys[2] || result.Streams[0].Codec != "av1" {
			t.Fatalf("incorrect AV1 join: %+v", result)
		}
		t.Logf("%s AV1 join: requested=%s actual=%s", container, plan.Duration(), result.Duration)
	}
	if hashMedia(t, path) != original {
		t.Fatal("OBS fixture changed")
	}
}

func TestJoinStreamCompatibility(t *testing.T) {
	makeStreams := func() []probe.Stream {
		base := domain.Rational{Numerator: 1, Denominator: 1000}
		sampleRate := int64(48000)
		return []probe.Stream{{Type: "video", Codec: "h264", TimeBase: &base, ExtradataHash: "SHA256:video", Video: &probe.Video{Width: 160, Height: 90}}, {Type: "audio", Codec: "aac", TimeBase: &base, ExtradataHash: "SHA256:audio", Audio: &probe.Audio{SampleRate: &sampleRate, Channels: 2, ChannelLayout: "stereo"}}}
	}
	if !compatibleJoinStreams(makeStreams(), makeStreams(), true) {
		t.Fatal("identical layouts rejected")
	}
	for _, change := range []func([]probe.Stream){
		func(s []probe.Stream) { s[0].Codec = "hevc" }, func(s []probe.Stream) { s[0].ExtradataHash = "different" },
		func(s []probe.Stream) { s[0].TimeBase = &domain.Rational{Numerator: 1, Denominator: 2000} },
		func(s []probe.Stream) { s[0].Video.Width++ }, func(s []probe.Stream) { s[1].Audio.Channels = 1 },
		func(s []probe.Stream) { *s[1].Audio.SampleRate = 44100 },
	} {
		a, b := makeStreams(), makeStreams()
		change(b)
		if compatibleJoinStreams(a, b, true) {
			t.Fatal("incompatible join accepted")
		}
	}
}

func TestJoinTimestampRounding(t *testing.T) {
	for value, want := range map[time.Duration]string{-14 * time.Millisecond: "-0.014000", -2083333 * time.Microsecond: "-2.083333", 0: "0.000000", 12500 * time.Millisecond: "12.500000"} {
		if got := microsecondsText(value); got != want {
			t.Fatalf("inpoint %s formatted as %q", value, got)
		}
	}
	for _, test := range []struct{ in, want time.Duration }{{0, 0}, {1, time.Microsecond}, {time.Microsecond, time.Microsecond}, {time.Microsecond + 1, 2 * time.Microsecond}} {
		got, err := ceilMicroseconds(test.in)
		if err != nil || got != test.want {
			t.Fatalf("round %s: %s %v", test.in, got, err)
		}
	}
	if _, err := ceilMicroseconds(time.Duration(math.MaxInt64)); err == nil {
		t.Fatal("overflow accepted")
	}
	if _, err := ceilMicroseconds(-1); err == nil {
		t.Fatal("negative span accepted")
	}
}

func TestMP4JoinVideoPacketSpacing(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 15360}
	parts := []joinedPart{
		{metadata: probe.Metadata{Streams: []probe.Stream{{TimeBase: &base}}}, edges: []packetEdges{{maxPTSDTS: 128051, maxPTS: 128051, maxDuration: 256, maxKnown: true}}},
		{metadata: probe.Metadata{Streams: []probe.Stream{{TimeBase: &base}}}, edges: []packetEdges{{firstDTS: 287, firstPTS: 287, firstKnown: true}}, offset: 8362667 * time.Microsecond},
	}
	pts, dts, duration := int64(128051), int64(128051), int64(687)
	packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}
	end, extended, err := mp4JoinPacketEnd(parts, 0, 0, base, packet)
	if err != nil || !extended || end != 8381380208*time.Nanosecond {
		t.Fatalf("valid MP4 hold rejected: %s %v %v", end, extended, err)
	}
	for _, value := range []*int64{&dts, &duration} {
		*value++
		if _, _, err := mp4JoinPacketEnd(parts, 0, 0, base, packet); err == nil {
			t.Fatal("one-tick packet timing corruption accepted")
		}
		*value--
	}
	parts[1].offset = 0
	if _, _, err := mp4JoinPacketEnd(parts, 0, 0, base, packet); err == nil {
		t.Fatal("backward decode spacing accepted")
	}
}

func TestMP4JoinAudioPacketSpacing(t *testing.T) {
	base := domain.Rational{Numerator: 1, Denominator: 44100}
	parts := []joinedPart{
		{metadata: probe.Metadata{Streams: []probe.Stream{{TimeBase: &base}}}, edges: []packetEdges{{maxPTSDTS: 88262, maxPTS: 88262, maxDuration: 1024, maxKnown: true}}},
		{metadata: probe.Metadata{Streams: []probe.Stream{{TimeBase: &base}}}, edges: []packetEdges{{firstDTS: 0, firstPTS: 0, firstKnown: true}}, offset: 2026667 * time.Microsecond},
	}
	pts, dts, duration := int64(88262), int64(88262), int64(1114)
	packet := probe.Packet{PTS: &pts, DTS: &dts, Duration: &duration}
	end, extended, err := mp4JoinPacketEnd(parts, 0, 0, base, packet)
	if err != nil || !extended || end != 2026666667*time.Nanosecond {
		t.Fatalf("exact AAC boundary spacing rejected: %s %v %v", end, extended, err)
	}
	for _, value := range []*int64{&dts, &duration} {
		*value++
		if _, _, err := mp4JoinPacketEnd(parts, 0, 0, base, packet); err == nil {
			t.Fatal("corrupt AAC boundary timing was accepted")
		}
		*value--
	}
	duration = 1024
	if _, extended, err := mp4JoinPacketEnd(parts, 0, 0, base, packet); err != nil || extended {
		t.Fatalf("unchanged coded duration rejected: %v %v", extended, err)
	}
}

func TestJoinVideoWithoutBFramesAndFractionalAudio(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set media tool paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	w, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	media, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=60", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-t", "10", "-c:v", "libx264", "-g", "125", "-bf", "0", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac"}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	r := testRequest(2083333333*time.Nanosecond, 4166666667*time.Nanosecond)
	r.Path, r.AudioStreams = media.OutputPath, []int{1}
	r.Ranges = append(r.Ranges, testRequest(6250*time.Millisecond, 8333333333*time.Nanosecond).Ranges...)
	plan, err := PrepareJoin(ctx, tools, r)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ExportJoin(ctx, tools, plan, filepath.Join(t.TempDir(), "joined.mp4"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 2 || len(result.Ranges) != 2 || absDuration(result.Duration-plan.Duration()) > time.Microsecond {
		t.Fatalf("fractional audio/video join changed layout or length: %+v", result)
	}
	if result.Ranges[0].OutputEnd <= plan.Ranges()[0].OutputEnd {
		t.Fatal("MP4 frame hold was not reported in actual output bounds")
	}
}

func TestJoinRealAV1Audio(t *testing.T) {
	path := os.Getenv("VIDEO_EDITOR_JOIN_AUDIO")
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if path == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_JOIN_AUDIO to the retained AV1/AAC regression recording")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	original := hashMedia(t, path)
	r := testRequest(12500*time.Millisecond, 20833333333*time.Nanosecond)
	r.Path, r.AudioStreams = path, []int{1}
	r.Ranges = append(r.Ranges, testRequest(25*time.Second, 33333333333*time.Nanosecond).Ranges...)
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		r.Settings.Container = container
		if container == domain.MKV {
			if _, err := PrepareJoin(ctx, tools, r); err == nil || !strings.Contains(err.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
				t.Fatalf("partial audio packet boundary was not rejected for MKV: %v", err)
			}
			continue
		}
		plan, err := PrepareJoin(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		result, err := ExportJoin(ctx, tools, plan, filepath.Join(t.TempDir(), "joined."+string(container)), true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Streams) != 2 || result.Streams[0].Codec != "av1" || result.Streams[1].Codec != "aac" || absDuration(result.Duration-plan.Duration()) > time.Millisecond {
			t.Fatalf("real AV1/AAC join failed: %+v", result)
		}
		t.Logf("%s: duration=%s; streams=%+v", container, result.Duration, result.Streams)
	}
	if hashMedia(t, path) != original {
		t.Fatal("source recording changed")
	}
}
