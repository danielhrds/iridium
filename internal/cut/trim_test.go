package cut

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/testmedia/require"
)

func TestTrimExportIntegration(t *testing.T) {
	tools := require.Tools(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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
	generate := func(name string, args ...string) string {
		t.Helper()
		r, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: name})
		if err != nil {
			t.Fatal(err)
		}
		return r.OutputPath
	}
	video := generate("source espaço 試験.mp4", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-t", "6", "-an", "-c:v", "libx264", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2")
	before := hashMedia(t, video)
	for _, format := range []domain.Container{domain.MP4, domain.MKV} {
		r := testRequest(2*time.Second, 4*time.Second)
		r.Path = video
		r.Settings.Container = format
		plan, err := PrepareTrim(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Adjusted {
			t.Fatalf("aligned video unexpectedly adjusted: %+v", plan.Bounds())
		}
		if _, err := ExportTrim(ctx, tools, plan, video, false, nil); err == nil {
			t.Fatal("source accepted as destination")
		}
		out := filepath.Join(w.Directory(), "output."+string(format))
		result, err := ExportTrim(ctx, tools, plan, out, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Path != out || len(result.Streams) != 1 || absDuration(result.Duration-2*time.Second) > time.Millisecond {
			t.Fatalf("incorrect effective bounds: %+v", result)
		}
		t.Logf("%s B-frame result: %+v", format, result)
		if _, err := ExportTrim(ctx, tools, plan, out, false, nil); err == nil {
			t.Fatal("existing destination overwritten")
		}
		if hashMedia(t, video) != before {
			t.Fatal("source changed")
		}
	}
	r := testRequest(2300*time.Millisecond, 3700*time.Millisecond)
	r.Path = video
	if _, err := PrepareTrim(ctx, tools, r); err == nil {
		t.Fatal("unverified video boundaries accepted")
	} else {
		var boundaryError *VideoBoundaryError
		if !errors.As(err, &boundaryError) || !boundaryError.Range.In.PreviousVerified || !boundaryError.Range.Out.NextVerified {
			t.Fatalf("unsafe cut lost actionable exact boundaries: %v", err)
		}
	}
	r = testRequest(0, 2*time.Second)
	r.Path = video
	r.Ranges = append(r.Ranges, testRequest(4*time.Second, 6*time.Second).Ranges...)
	if _, err := PrepareTrim(ctx, tools, r); err == nil {
		t.Fatal("multiple intervals accepted by single trim")
	}
	audio := generate("two-audio.mp4", "-i", video, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "6", "-c:v", "copy", "-c:a", "aac")
	r = testRequest(2*time.Second, 4*time.Second)
	r.Path = audio
	r.AudioStreams = []int{1, 2}
	r.Settings.Container = domain.MKV
	if _, err := PrepareTrim(ctx, tools, r); err == nil || !strings.Contains(err.Error(), "Matroska cannot safely present audio packets crossing a cut boundary") {
		t.Fatalf("partial audio packet boundary was not rejected for MKV: %v", err)
	}
	r.Settings.Container = domain.MP4
	plan, err := PrepareTrim(ctx, tools, r)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Adjusted || len(plan.Bounds()) != 3 {
		t.Fatalf("audio adjustments not reported: %+v", plan.Bounds())
	}
	out := filepath.Join(w.Directory(), "audio-output.mp4")
	if _, err := ExportTrim(ctx, tools, plan, out, false, nil); err == nil {
		t.Fatal("adjustments did not require consent")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("unaccepted output created")
	}
	result, err := ExportTrim(ctx, tools, plan, out, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 3 {
		t.Fatal("independent audio stream lost")
	}
	for n, s := range result.Streams {
		accepted := plan.Bounds()[n]
		if absDuration(s.Start-accepted.Start) > time.Millisecond || absDuration(s.End-accepted.End) > time.Millisecond {
			t.Fatalf("content outside accepted packet bounds: %+v, accepted %+v", s, accepted)
		}
	}
	t.Logf("independent audio effective bounds: %+v", result.Streams)
	whole := generate("whole-source.mp4", "-i", video, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=6.25", "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=5.5", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-c:v", "copy", "-c:a", "aac")
	wholeHash := hashMedia(t, whole)
	wholeRequest := Request{Path: whole, VideoStream: 0, AudioStreams: []int{1, 2}, WholeSource: true, Settings: domain.ExportSettings{Mode: domain.StreamCopy, Container: domain.MP4}}
	wholePlan, err := PrepareTrim(ctx, tools, wholeRequest)
	if err != nil {
		t.Fatal(err)
	}
	if wholePlan.Adjusted || wholePlan.Bounds()[0].End >= wholePlan.Bounds()[1].End || wholePlan.Bounds()[2].End >= wholePlan.Bounds()[0].End {
		t.Fatalf("whole-source stream durations were changed: %+v", wholePlan.Bounds())
	}
	wholeResult, err := ExportTrim(ctx, tools, wholePlan, filepath.Join(w.Directory(), "whole-output.mp4"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(wholeResult.Streams) != 3 || hashMedia(t, whole) != wholeHash {
		t.Fatal("whole-source export changed its source or selected streams")
	}
	for _, kind := range []string{"cancel", "source-change", "collision", "corrupt-output"} {
		t.Run(kind, func(t *testing.T) {
			r := testRequest(0, 2*time.Second)
			r.Path = video
			p, err := PrepareTrim(ctx, tools, r)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(w.Directory(), kind+".mp4")
			child, stop := context.WithCancel(ctx)
			defer stop()
			callback := func(status string) {
				if strings.HasPrefix(status, "Checking") {
					switch kind {
					case "cancel":
						stop()
					case "source-change":
						info, _ := os.Stat(video)
						if err := os.Chtimes(video, info.ModTime(), info.ModTime().Add(time.Second)); err != nil {
							t.Error(err)
						}
					case "collision":
						if err := os.WriteFile(out, []byte("preserve this"), 0600); err != nil {
							t.Error(err)
						}
					case "corrupt-output":
						paths, _ := filepath.Glob(filepath.Join(w.Directory(), "video-editor-*", "trim.mp4"))
						if len(paths) != 1 {
							t.Errorf("expected one owned output, got %v", paths)
						} else if err := os.WriteFile(paths[0], []byte("invalid output"), 0600); err != nil {
							t.Error(err)
						}
					}
				}
			}
			_, err = ExportTrim(child, tools, p, out, false, callback)
			if err == nil {
				t.Fatal("unsafe/cancelled export succeeded")
			}
			if kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel reason lost: %v", err)
			}
			if kind == "collision" {
				data, _ := os.ReadFile(out)
				if string(data) != "preserve this" {
					t.Fatal("destination collision destroyed data")
				}
			} else if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("failed export was published")
			}
			matches, _ := filepath.Glob(filepath.Join(w.Directory(), "video-editor-*"))
			if len(matches) != 0 {
				t.Fatalf("temporary export leaked: %v", matches)
			}
		})
	}
	if hashMedia(t, video) != before {
		t.Fatal("export modified source payload")
	}
	if obs := os.Getenv("VIDEO_EDITOR_CUT_OBS"); obs != "" {
		probeReq := testRequest(0, time.Second)
		probeReq.Path = obs
		probeReq.Settings.Container = domain.MKV
		report, err := Inspect(ctx, tools, probeReq)
		if err != nil || len(report.Ranges) != 1 || report.Ranges[0].Out.Next == nil {
			t.Fatalf("inspect OBS keyframe: %v %+v", err, report)
		}
		r := testRequest(0, *report.Ranges[0].Out.Next)
		r.Path = obs
		r.Settings.Container = domain.MKV
		p, err := PrepareTrim(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		obsHash := hashMedia(t, obs)
		result, err := ExportTrim(ctx, tools, p, filepath.Join(w.Directory(), "obs.mkv"), true, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("OBS AV1 effective bounds: %+v", result)
		r.Settings.Container = domain.MP4
		p, err = PrepareTrim(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		if result, err = ExportTrim(ctx, tools, p, filepath.Join(w.Directory(), "obs.mp4"), true, nil); err != nil {
			t.Fatal(err)
		}
		t.Logf("OBS AV1 MP4 effective bounds: %+v", result)
		if hashMedia(t, obs) != obsHash {
			t.Fatal("OBS input changed")
		}
	}
}

func TestMatroskaAudioBoundaryValidation(t *testing.T) {
	for _, test := range []struct {
		name      string
		container domain.Container
		streams   []trimStream
		wantError bool
	}{{"partial leading audio packet", domain.MKV, []trimStream{{metadata: probe.Stream{Index: 1, Audio: &probe.Audio{}}, minPTS: 1990 * time.Millisecond, maxEnd: 4 * time.Second}}, true},
		{"partial trailing audio packet", domain.MKV, []trimStream{{metadata: probe.Stream{Index: 1, Audio: &probe.Audio{}}, minPTS: 2 * time.Second, maxEnd: 4010 * time.Millisecond}}, true},
		{"packet aligned audio", domain.MKV, []trimStream{{metadata: probe.Stream{Index: 1, Audio: &probe.Audio{}}, minPTS: 2 * time.Second, maxEnd: 4 * time.Second}}, false},
		{"video only", domain.MKV, nil, false},
		{"MP4 permits partial audio packets", domain.MP4, []trimStream{{metadata: probe.Stream{Index: 1, Audio: &probe.Audio{}}, minPTS: 1990 * time.Millisecond, maxEnd: 4010 * time.Millisecond}}, false}} {
		t.Run(test.name, func(t *testing.T) {
			plan := &TrimPlan{request: Request{Settings: domain.ExportSettings{Container: test.container}}, start: 2 * time.Second, end: 4 * time.Second, streams: test.streams}
			err := validateMkvAudioBoundaries(plan)
			if (err != nil) != test.wantError {
				t.Fatalf("validation error=%v, wantError=%t", err, test.wantError)
			}
		})
	}
}

func TestTrimmerCancellationAndBusyState(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	// Hold the first job in the bounded queue to test cancellation before start.
	worker := &Trimmer{tools: tools, jobs: make(chan trimJob, 1), done: make(chan struct{})}
	request := testRequest(0, time.Second)
	request.Path = filepath.Join(t.TempDir(), "missing.mp4")
	if !worker.Prepare(request) {
		t.Fatal("first preparation refused")
	}
	if worker.Prepare(request) {
		t.Fatal("unbounded jobs accepted")
	}
	worker.Cancel()
	worker.Close()
	go worker.run()
	await(t, worker.Done())
	if worker.Prepare(request) || worker.Export("unused.mp4", true) {
		t.Fatal("closed worker accepted work")
	}
}

func TestSourceTickConversion(t *testing.T) {
	for _, ticks := range []int64{-96000, 0, 96000} {
		got, err := sourceTicks(time.Duration(ticks)*time.Second/48000, domain.Rational{Numerator: 1, Denominator: 48000})
		if err != nil || got != ticks {
			t.Fatalf("audio time conversion: %d %v", got, err)
		}
	}
}
