package exportqueue

import (
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func queueFixture(t *testing.T) (context.Context, mediatools.Paths, Input) {
	t.Helper()
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH and VIDEO_EDITOR_FFPROBE_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	input := queueInput(t.TempDir(), "output")
	arguments := []string{"-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "2", "-c:v", "libx264", "-preset", "ultrafast", "-g", "15", "-bf", "0", "-c:a", "aac", input.Request.Project.Assets[0].Path}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, arguments...).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v; %s", err, output)
	}
	input.Request.Project.Assets[0].Streams = append(input.Request.Project.Assets[0].Streams, domain.Stream{Index: 1, Kind: domain.AudioStream, Codec: "aac"})
	input.Request.AudioStreams = []int{1}
	input.Profile.Speed = "veryfast"
	return ctx, tools, input
}

func TestQueueExportsRestoredModesIntegration(t *testing.T) {
	ctx, tools, input := queueFixture(t)
	original, _ := os.ReadFile(input.Request.Project.Assets[0].Path)
	originalHash := sha256.Sum256(original)
	path := filepath.Join(t.TempDir(), "queue.json")
	wake := make(chan struct{}, 1)
	m := New(Options{Path: path, Tools: tools, Resources: reencode.Resources{BufferedFrames: 64, Threads: 2}, Wake: func() { signal(wake) }})
	t.Cleanup(func() { m.Close(); <-m.Done() })
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	for _, mode := range []domain.ExportMode{domain.Reencode, domain.Hybrid, domain.StreamCopy} {
		job := input
		job.Request = input.Request.Clone()
		job.Request.Settings.Mode = mode
		job.Destination = filepath.Join(filepath.Dir(input.Destination), string(mode)+".mp4")
		if mode == domain.StreamCopy {
			job.Profile = reencode.Profile{}
			job.CopyWholeSource = true
			plan, err := cut.PrepareTrim(ctx, tools, CopyRequest(job))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.AddPreparedCopy(job, plan, nil); err != nil {
				t.Fatal(err)
			}
		} else {
			if mode == domain.Reencode {
				job.Request.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
				job.Request.Settings.MaxBytes = new(int64(1_000_000))
			} else {
				job.Request.Project.Clips[0].AudioGains = []domain.AudioGain{{Stream: 1, Decibels: -6}}
			}
			if _, err := m.Add(job); err != nil {
				t.Fatal(err)
			}
		}
	}
	joined := input
	joined.Request = input.Request.Clone()
	joined.Request.Settings.Mode = domain.StreamCopy
	joined.Profile = reencode.Profile{}
	joined.Destination = filepath.Join(filepath.Dir(input.Destination), "joined.mp4")
	first := joined.Request.Project.Clips[0]
	first.Range.End.Ticks = 30
	second := first
	second.ID = "second"
	second.Range.Start.Ticks, second.Range.End.Ticks = 45, 60
	joined.Request.Project.Clips = []domain.Clip{first, second}
	plan, err := cut.PrepareJoin(ctx, tools, CopyRequest(joined))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddPreparedCopy(joined, nil, plan); err != nil {
		t.Fatal(err)
	}
	m.Close()
	<-m.Done()
	m = New(Options{Path: path, Tools: tools, Resources: reencode.Resources{BufferedFrames: 64, Threads: 2}, Wake: func() { signal(wake) }})
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	if m.Snapshot().Enabled {
		t.Fatal("restored queue started automatically")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { s := m.Snapshot(); return !s.Enabled && s.RunningID == 0 })
	for _, row := range m.Rows() {
		if row.State != Completed {
			t.Fatalf("job %d: %s: %s", row.ID, row.State, row.Error)
		}
		metadata, err := probe.Read(ctx, tools.FFprobe, row.Destination)
		if err != nil {
			t.Fatal(err)
		}
		if len(metadata.Streams) != 2 || metadata.Streams[0].Video == nil || metadata.Streams[1].Audio == nil {
			t.Fatalf("output streams: %+v", metadata)
		}
		if output, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-nostdin", "-i", row.Destination, "-f", "null", "-").CombinedOutput(); err != nil {
			t.Fatalf("decode: %v; %s", err, output)
		}
		if strings.HasSuffix(row.Destination, "reencode.mp4") {
			info, _ := os.Stat(row.Destination)
			if info.Size() > 1_000_000 {
				t.Fatal("size maximum exceeded")
			}
		}
	}
	current, _ := os.ReadFile(input.Request.Project.Assets[0].Path)
	if sha256.Sum256(current) != originalHash {
		t.Fatal("source media was modified")
	}
}

func TestQueueReviewAndDestinationProtectionIntegration(t *testing.T) {
	ctx, tools, input := queueFixture(t)
	input.Request.Settings.Mode, input.Profile, input.CopyWholeSource = domain.StreamCopy, reencode.Profile{}, true
	plan, err := cut.PrepareTrim(ctx, tools, CopyRequest(input))
	if err != nil {
		t.Fatal(err)
	}
	input.CopyReview, err = plan.ReviewKey(CopyRequest(input))
	if err != nil {
		t.Fatal(err)
	}
	different := CopyRequest(input)
	different.WholeSource = false
	different.Ranges = []domain.TimeRange{input.Request.Project.Clips[0].Range}
	if _, err := plan.ReviewKey(different); err == nil {
		t.Fatal("whole-source approval accepted for an explicit trim")
	}
	info, err := os.Stat(input.Request.Project.Assets[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	modified := info.ModTime().Add(5 * time.Second)
	if err := os.Chtimes(input.Request.Project.Assets[0].Path, modified, modified); err != nil {
		t.Fatal(err)
	}
	update := func(reencode.Update) {}
	if err := execute(ctx, tools, reencode.Resources{}, input, nil, update); err == nil || !strings.Contains(err.Error(), "changed since review") {
		t.Fatalf("changed source review: %v", err)
	}
	existing := []byte("valid existing destination")
	if err := os.WriteFile(input.Destination, existing, 0600); err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, tools, reencode.Resources{}, input, &preparedCopy{trim: plan}, update); err == nil {
		t.Fatal("existing destination accepted")
	}
	got, _ := os.ReadFile(input.Destination)
	if string(got) != string(existing) {
		t.Fatal("existing output overwritten")
	}
}
