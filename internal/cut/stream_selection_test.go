package cut

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
)

func TestLosslessStreamSelectionIntegration(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set media tool paths or run scripts/dev.ps1 cut-check")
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
	media, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100",
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "8",
		"-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2", "-c:a", "aac", "-ac:a:1", "2",
	}, OutputName: "source espaço 試験.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	original := hashMedia(t, media.OutputPath)
	source := inspectCopiedMedia(t, ctx, tools.FFprobe, media.OutputPath)
	if len(source.Streams) != 3 || source.Streams[1].SampleRate != "48000" || source.Streams[1].Channels != 1 || source.Streams[2].SampleRate != "44100" || source.Streams[2].Channels != 2 {
		t.Fatalf("fixture does not distinguish independent audio tracks: %+v", source.Streams)
	}
	for _, container := range []domain.Container{domain.MP4, domain.MKV} {
		for _, joined := range []bool{false, true} {
			for _, selection := range []struct {
				name  string
				audio []int
			}{{"no-audio", nil}, {"mic-only", []int{2}}, {"mic-before-game", []int{2, 1}}} {
				// Every MKV selection with audio reaches the same boundary rejection.
				if container == domain.MKV && selection.name == "mic-only" {
					continue
				}
				t.Run(fmt.Sprintf("%s-join-%t-%s", container, joined, selection.name), func(t *testing.T) {
					r := testRequest(2*time.Second, 4*time.Second)
					r.Path, r.AudioStreams, r.Settings.Container = media.OutputPath, selection.audio, container
					spans := [][2]time.Duration{{2 * time.Second, 4 * time.Second}}
					if joined {
						r.Ranges = append(testRequest(4*time.Second, 6*time.Second).Ranges, testRequest(0, 2*time.Second).Ranges...)
						spans = [][2]time.Duration{{4 * time.Second, 6 * time.Second}, {0, 2 * time.Second}}
					}
					out := filepath.Join(t.TempDir(), "copied espaço 試験."+string(container))
					if container == domain.MKV && len(selection.audio) != 0 {
						var err error
						if joined {
							_, err = PrepareJoin(ctx, tools, r)
						} else {
							_, err = PrepareTrim(ctx, tools, r)
						}
						if err == nil || !strings.Contains(err.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
							t.Fatalf("partial audio packet boundary was not rejected for MKV: %v", err)
						}
						if _, err := os.Stat(out); !os.IsNotExist(err) {
							t.Fatal("ineligible MKV audio output was created")
						}
						t.Log("MKV partial audio packet boundaries rejected before export")
						return
					}
					var exported TrimResult
					if joined {
						plan, err := PrepareJoin(ctx, tools, r)
						if err != nil {
							t.Fatal(err)
						}
						exported, err = ExportJoin(ctx, tools, plan, out, true, nil)
						if err != nil {
							t.Fatal(err)
						}
					} else {
						plan, err := PrepareTrim(ctx, tools, r)
						if err != nil {
							t.Fatal(err)
						}
						exported, err = ExportTrim(ctx, tools, plan, out, true, nil)
						if err != nil {
							t.Fatal(err)
						}
					}
					// Inspect the actual file independently of TrimResult and plan internals.
					output := inspectCopiedMedia(t, ctx, tools.FFprobe, out)
					indices := append([]int{0}, selection.audio...)
					if len(output.Streams) != len(indices) {
						t.Fatalf("ffprobe found %d streams; want video plus %v", len(output.Streams), selection.audio)
					}
					for slot, index := range indices {
						got, want := output.Streams[slot], source.Streams[index]
						if got.Index != slot || got.Codec != want.Codec || got.Kind != want.Kind || got.Width != want.Width || got.Height != want.Height || got.SampleRate != want.SampleRate || got.Channels != want.Channels {
							t.Fatalf("output #%d does not preserve source #%d: got %+v want %+v", slot, index, got, want)
						}
						expected := selectedPacketHashes(t, source, index, spans)
						var actual []string
						for _, packet := range output.Packets {
							if packet.Stream == slot {
								actual = append(actual, packet.Hash)
							}
						}
						if !slices.Equal(actual, expected) {
							t.Fatalf("source #%d packet content/order changed in output #%d: got %d packets, want %d", index, slot, len(actual), len(expected))
						}
						if want.Kind == "audio" && container == domain.MP4 {
							for spanIndex, span := range spans {
								outputStart := time.Duration(0)
								if joined {
									rangeResult := exported.Ranges[spanIndex]
									sourceOrigin := rangeResult.SourceStart
									for _, stream := range rangeResult.Streams {
										sourceOrigin = min(sourceOrigin, stream.Start)
									}
									outputStart = span[0] + rangeResult.OutputStart - sourceOrigin
								}
								sourceSamples := decodedAudioSamples(t, ctx, tools.FFmpeg, media.OutputPath, index, want.Channels, span[0], span[1])
								outputSamples := decodedAudioSamples(t, ctx, tools.FFmpeg, out, slot, got.Channels, outputStart, outputStart+span[1]-span[0])
								if difference := absSampleDifference(sourceSamples, outputSamples); difference > 1 {
									t.Fatalf("source #%d decoded %d samples in %s..%s; output #%d decoded %d in %s..%s", index, sourceSamples, span[0], span[1], slot, outputSamples, outputStart, outputStart+span[1]-span[0])
								}
							}
						}
					}
					duration, err := time.ParseDuration(output.Format.Duration + "s")
					wantDuration := time.Duration(len(spans)) * 2 * time.Second
					// Two source spans can retain four whole AAC edge packets.
					if err != nil || absDuration(duration-wantDuration) > 100*time.Millisecond {
						t.Fatalf("implausible ffprobe duration: %q; want approximately %s", output.Format.Duration, wantDuration)
					}
					decode, err := ffmpeg.NewWorkspace(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := decode.Close(); err != nil {
							t.Error(err)
						}
					}()
					if _, err := decode.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{"-v", "error", "-xerror", "-err_detect", "explode", "-threads", "2", "-i", out, "-map", "0:v", "-map", "0:a?", "-f", "null"}, OutputName: "decode.null"}); err != nil {
						t.Fatal(err)
					}
					t.Logf("ffprobe verified %d streams, ordered packet hashes and %s duration; full decode passed", len(indices), duration)
				})
			}
		}
	}
	if hashMedia(t, media.OutputPath) != original {
		t.Fatal("source changed during stream-selection exports")
	}
}

func decodedAudioSamples(t *testing.T, ctx context.Context, executable, path string, stream, channels int, start, end time.Duration) int64 {
	t.Helper()
	workspace, err := ffmpeg.NewWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := workspace.Close(); err != nil {
			t.Error(err)
		}
	}()
	filter := fmt.Sprintf("atrim=start=%.9f:end=%.9f,asetpts=PTS-STARTPTS", start.Seconds(), end.Seconds())
	result, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{
		"-v", "error", "-threads", "2", "-i", path, "-map", fmt.Sprintf("0:%d", stream), "-af", filter, "-c:a", "pcm_s16le", "-f", "s16le",
	}, OutputName: "decoded.pcm"})
	if err != nil {
		t.Fatalf("decode selected audio samples for stream #%d: %v", stream, err)
	}
	info, err := os.Stat(result.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if channels <= 0 {
		t.Fatalf("invalid channel count %d", channels)
	}
	bytesPerSampleFrame := int64(channels * 2)
	if info.Size()%bytesPerSampleFrame != 0 {
		t.Fatalf("decoded PCM size %d is invalid for %d channels", info.Size(), channels)
	}
	return info.Size() / bytesPerSampleFrame
}

func absSampleDifference(a, b int64) int64 {
	if a >= b {
		return a - b
	}
	return b - a
}

type copiedStream struct {
	Index      int    `json:"index"`
	Kind       string `json:"codec_type"`
	Codec      string `json:"codec_name"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	SampleRate string `json:"sample_rate"`
	Channels   int    `json:"channels"`
}

type copiedMedia struct {
	Streams []copiedStream `json:"streams"`
	Packets []struct {
		Stream   int    `json:"stream_index"`
		PTS      string `json:"pts_time"`
		Duration string `json:"duration_time"`
		Hash     string `json:"data_hash"`
	} `json:"packets"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func inspectCopiedMedia(t *testing.T, ctx context.Context, executable, path string) copiedMedia {
	t.Helper()
	entries := "format=duration:stream=index,codec_type,codec_name,width,height,sample_rate,channels:packet=stream_index,pts_time,duration_time,data_hash:packet_side_data="
	command := exec.CommandContext(ctx, executable, "-v", "error", "-protocol_whitelist", "file", "-show_data_hash", "sha256", "-show_packets", "-show_entries", entries, "-of", "json", "-i", path)
	command.WaitDelay = time.Second
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			command.Env = append(command.Env, variable)
		}
	}
	data, err := command.Output()
	if err != nil {
		t.Fatalf("direct ffprobe inspection: %v", err)
	}
	var result copiedMedia
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func selectedPacketHashes(t *testing.T, source copiedMedia, stream int, spans [][2]time.Duration) []string {
	t.Helper()
	var result []string
	for _, span := range spans {
		for _, packet := range source.Packets {
			if packet.Stream != stream {
				continue
			}
			start, err := time.ParseDuration(packet.PTS + "s")
			if err != nil {
				t.Fatal(err)
			}
			duration, err := time.ParseDuration(packet.Duration + "s")
			if err != nil {
				t.Fatal(err)
			}
			end := start + duration
			inside := start >= span[0] && end <= span[1]
			if source.Streams[stream].Kind == "audio" {
				inside = end > span[0] && start < span[1]
			}
			if inside {
				if !strings.HasPrefix(packet.Hash, "SHA256:") || len(packet.Hash) != 71 {
					t.Fatal("ffprobe returned no packet SHA256")
				}
				result = append(result, packet.Hash)
			}
		}
	}
	if len(result) == 0 {
		t.Fatal("reference contains no selected packets")
	}
	return result
}
