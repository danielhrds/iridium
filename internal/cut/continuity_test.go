package cut

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

func TestDecodedCutContinuity(t *testing.T) {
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
	// Each second has flashes and tones close to both sides of a join.
	// The second independent audio stream deliberately lags the flashes by 20 ms.
	video := "color=black:s=96x64:r=60,drawbox=color=white:t=fill:enable='between(mod(n,60),3,4)+between(mod(n,60),54,55)'"
	audio := func(delay string, frequency int) string {
		return fmt.Sprintf("aevalsrc='0.5*sin(2*PI*%d*t)*(between(mod(t-%s,1),0.05,0.09)+between(mod(t-%s,1),0.90,0.94))':s=48000", frequency, delay, delay)
	}
	generated, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", video, "-f", "lavfi", "-i", audio("0", 1000), "-f", "lavfi", "-i", audio("0.02", 2000),
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "14", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac",
	}, OutputName: "markers.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	checkDecodedExports(t, ctx, w, tools, generated.OutputPath, "cfr")
	mixed, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-i", generated.OutputPath, "-map", "0", "-c", "copy", "-c:a:1", "aac", "-ar:a:1", "44100", "-ac:a:1", "2",
	}, OutputName: "markers-mixed-rates.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	checkDecodedExports(t, ctx, w, tools, mixed.OutputPath, "mixed-rates")
	vfr, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-i", generated.OutputPath, "-map", "0", "-vf", "select='not(eq(mod(n,6),2))'", "-fps_mode", "vfr",
		"-c:v", "libx264", "-g", "50", "-bf", "0", "-sc_threshold", "0", "-threads", "2", "-c:a", "copy",
	}, OutputName: "markers-vfr.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	checkDecodedExports(t, ctx, w, tools, vfr.OutputPath, "vfr")
}

func checkDecodedExports(t *testing.T, ctx context.Context, w *ffmpeg.Workspace, tools mediatools.Paths, path, name string) {
	t.Helper()
	original := hashMedia(t, path)
	source := decodedMarkers(t, ctx, w, tools.FFmpeg, path, name+"-source")
	if len(source[0]) != 28 || len(source[1]) != 28 || len(source[2]) != 28 {
		t.Fatalf("incomplete source markers: %v", source)
	}
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		for _, joined := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s-%s-join-%t", name, container, joined), func(t *testing.T) {
				r := testRequest(4*time.Second, 6*time.Second)
				r.Path, r.AudioStreams, r.Settings.Container = path, []int{1, 2}, container
				if joined {
					// Deliberately reverse source order and accumulate five joins.
					for _, start := range []time.Duration{0, 8, 2, 10, 6} {
						r.Ranges = append(r.Ranges, testRequest(start*time.Second, (start+2)*time.Second).Ranges...)
					}
				}
				if container == domain.MKV {
					var prepareErr error
					if joined {
						_, prepareErr = PrepareJoin(ctx, tools, r)
					} else {
						_, prepareErr = PrepareTrim(ctx, tools, r)
					}
					if prepareErr == nil || !strings.Contains(prepareErr.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
						t.Fatalf("partial audio packet boundary was not rejected for MKV: %v", prepareErr)
					}
					t.Log("MKV partial audio packet boundaries rejected before export")
					return
				}
				out := filepath.Join(t.TempDir(), "export."+string(container))
				var result TrimResult
				if joined {
					plan, err := PrepareJoin(ctx, tools, r)
					if err != nil {
						t.Fatal(err)
					}
					result, err = ExportJoin(ctx, tools, plan, out, true, nil)
					if err != nil {
						t.Fatal(err)
					}
				} else {
					plan, err := PrepareTrim(ctx, tools, r)
					if err != nil {
						t.Fatal(err)
					}
					result, err = ExportTrim(ctx, tools, plan, out, true, nil)
					if err != nil {
						t.Fatal(err)
					}
				}
				markers := decodedMarkers(t, ctx, w, tools.FFmpeg, out, fmt.Sprintf("%s-%s-%t", name, container, joined))
				want := [3][]time.Duration{}
				var positions []time.Duration
				for n, span := range r.Ranges {
					shift := -time.Duration(span.Start.Ticks)
					if joined {
						part := result.Ranges[n]
						origin := part.SourceStart
						for _, stream := range part.Streams {
							origin = min(origin, stream.Start)
						}
						shift = part.OutputStart - origin
					}
					for stream := range want {
						for _, at := range source[stream] {
							if at >= time.Duration(span.Start.Ticks) && at < time.Duration(span.End.Ticks) {
								want[stream] = append(want[stream], at)
								if stream == 0 {
									positions = append(positions, at+shift)
								}
							}
						}
					}
				}
				maxDrift, err := markerAVDrift(markers, want)
				if err != nil || maxDrift > 2*time.Millisecond {
					t.Fatalf("decoded A/V drift=%s: %v", maxDrift, err)
				}
				for n, at := range markers[0] {
					if absDuration(at-positions[n]) > 2*time.Millisecond {
						t.Errorf("flash %d moved from the planned presentation time %s to %s", n, positions[n], at)
					}
				}
				t.Logf("%d decoded flashes, two independent tone streams, max A/V offset change=%s, packet duration=%s", len(markers[0]), maxDrift, result.Duration)
			})
		}
	}
	// A known 250 ms error must be measured, rather than passing a self-consistent oracle.
	delayed, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-copyts", "-i", path, "-map", "0", "-c", "copy", "-bsf:a", "setts=pts=PTS+0.25/TB:dts=DTS+0.25/TB", "-avoid_negative_ts", "disabled",
	}, OutputName: name + "-delayed.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	bad := decodedMarkers(t, ctx, w, tools.FFmpeg, delayed.OutputPath, name+"-delayed")
	drift, err := markerAVDrift(bad, source)
	if err != nil || absDuration(drift-250*time.Millisecond) > time.Millisecond {
		t.Fatalf("known 250 ms desync was not measured: drift=%s error=%v", drift, err)
	}
	t.Logf("%s: known 250 ms desync measured as %s", name, drift)
	if hashMedia(t, path) != original {
		t.Fatal("source changed")
	}
}

func markerAVDrift(observed, expected [3][]time.Duration) (time.Duration, error) {
	if len(expected[0]) == 0 {
		return 0, fmt.Errorf("no reference flashes")
	}
	for stream := range expected {
		if len(expected[stream]) != len(expected[0]) || len(observed[stream]) != len(expected[0]) {
			return 0, fmt.Errorf("stream %d marker count=%d, want %d", stream, len(observed[stream]), len(expected[0]))
		}
	}
	var drift time.Duration
	for stream := 1; stream < len(expected); stream++ {
		for n, at := range observed[stream] {
			drift = max(drift, absDuration((at-observed[0][n])-(expected[stream][n]-expected[0][n])))
		}
	}
	return drift, nil
}

func TestExportRejectsInteriorTimingChanges(t *testing.T) {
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
	source, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000",
		"-t", "8", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac",
	}, OutputName: "source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		joined bool
		stream string
	}{{false, "a"}, {true, "a"}, {false, "v"}, {true, "v"}} {
		joined := test.joined
		t.Run(fmt.Sprintf("%s-join-%t", test.stream, joined), func(t *testing.T) {
			r := testRequest(0, 2*time.Second)
			r.Path, r.AudioStreams = source.OutputPath, []int{1}
			if joined {
				r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
			}
			dir := t.TempDir()
			out := filepath.Join(dir, "rejected.mp4")
			changed := false
			callback := func(status string) {
				if !strings.HasPrefix(status, "Checking") {
					return
				}
				pending, err := filepath.Glob(filepath.Join(dir, "video-editor-*", "*.mp4"))
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range pending {
					if filepath.Base(path) != "trim.mp4" && filepath.Base(path) != "joined.mp4" {
						continue
					}
					// Warp the middle of the first span by up to 100 ms, leaving
					// payloads, packet order and stream bounds unchanged.
					warp := "if(between(PTS*TB,0.2,1.8),0.1*sin((PTS*TB-0.2)*PI/1.6)/TB,0)"
					filter := "setts=pts='PTS+" + warp + "':dts='DTS+" + warp + "'"
					modified, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
						"-v", "error", "-copyts", "-i", path, "-map", "0", "-c", "copy", "-bsf:" + test.stream, filter, "-avoid_negative_ts", "disabled",
					}, OutputName: fmt.Sprintf("warped-%s-%t.mp4", test.stream, joined)})
					if err != nil {
						t.Fatal(err)
					}
					if packetSignature(t, ctx, tools.FFprobe, path) != packetSignature(t, ctx, tools.FFprobe, modified.OutputPath) {
						t.Fatal("timing fixture changed packet content, order, count or stream bounds")
					}
					data, err := os.ReadFile(modified.OutputPath)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, data, 0600); err != nil {
						t.Fatal(err)
					}
					changed = true
				}
			}
			if joined {
				var plan *JoinPlan
				plan, err = PrepareJoin(ctx, tools, r)
				if err != nil {
					t.Fatal(err)
				}
				_, err = ExportJoin(ctx, tools, plan, out, true, callback)
			} else {
				var plan *TrimPlan
				plan, err = PrepareTrim(ctx, tools, r)
				if err != nil {
					t.Fatal(err)
				}
				_, err = ExportTrim(ctx, tools, plan, out, true, callback)
			}
			if !changed || err == nil || !strings.Contains(err.Error(), "timing") {
				t.Fatalf("interior timestamp warp was not rejected clearly: modified=%t, error=%v", changed, err)
			}
			t.Logf("rejected: %v", err)
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("invalid timing was published")
			}
			if pending, _ := filepath.Glob(filepath.Join(dir, "video-editor-*")); len(pending) != 0 {
				t.Fatalf("failed export leaked temporary files: %v", pending)
			}
		})
	}
}

func packetSignature(t *testing.T, ctx context.Context, executable, path string) [2]string {
	t.Helper()
	digests := [2]hash.Hash{sha256.New(), sha256.New()}
	var counts [2]int
	var starts, ends [2]int64
	err := probe.ScanPacketHashes(ctx, executable, path, func(packet probe.Packet) error {
		if packet.Stream < 0 || packet.Stream >= len(counts) || packet.PTS == nil || packet.Duration == nil || counts[packet.Stream] >= 2000 {
			return fmt.Errorf("unexpected timing fixture packet")
		}
		n := packet.Stream
		if counts[n] == 0 {
			starts[n], ends[n] = *packet.PTS, *packet.PTS+*packet.Duration
		}
		starts[n], ends[n] = min(starts[n], *packet.PTS), max(ends[n], *packet.PTS+*packet.Duration)
		counts[n]++
		_, _ = digests[n].Write([]byte(packet.Hash))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var result [2]string
	for n := range result {
		result[n] = fmt.Sprintf("%d:%x:%d:%d", counts[n], digests[n].Sum(nil), starts[n], ends[n])
	}
	return result
}

func decodedMarkers(t *testing.T, ctx context.Context, w *ffmpeg.Workspace, executable, path, name string) [3][]time.Duration {
	t.Helper()
	var markers [3][]time.Duration
	for stream := range markers {
		args := []string{"-v", "error", "-copyts", "-protocol_whitelist", "file", "-i", path, "-map", fmt.Sprintf("0:%d", stream)}
		trace := fmt.Sprintf("%s-%d.txt", name, stream)
		pattern := `lavfi.black_end=([0-9.]+)`
		if stream == 0 {
			args = append(args, "-vf", "blackdetect=d=0.01:pix_th=0.1:pic_th=0.95,metadata=print:key=lavfi.black_end:file="+trace, "-fps_mode", "passthrough")
		} else {
			args = append(args, "-af", "silencedetect=noise=-30dB:duration=0.01,ametadata=print:key=lavfi.silence_end:file="+trace)
			pattern = `lavfi.silence_end=([0-9.]+)`
		}
		args = append(args, "-f", "null")
		r, err := w.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: args, OutputName: fmt.Sprintf("%s-%d.null", name, stream)})
		if err != nil || r.LogTruncated {
			t.Fatalf("decode markers: %v; truncated=%t; %s", err, r.LogTruncated, r.Log)
		}
		data, err := os.ReadFile(filepath.Join(w.Directory(), trace))
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(data), -1) {
			at, err := time.ParseDuration(match[1] + "s")
			if err != nil {
				t.Fatal(err)
			}
			markers[stream] = append(markers[stream], at)
		}
	}
	return markers
}
