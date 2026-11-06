package exportqueue

import (
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/domain"
	"video-editor/internal/encodercaps"
	"video-editor/internal/exportfile"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/reencode"
)

func queueFixture(t *testing.T) (context.Context, mediatools.Paths, Input) {
	t.Helper()
	return queueFixtureDuration(t, 2)
}

func queueFixtureDuration(t *testing.T, seconds int64) (context.Context, mediatools.Paths, Input) {
	t.Helper()
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH and VIDEO_EDITOR_FFPROBE_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	input := queueInput(t.TempDir(), "output")
	input.Request.Project.Assets[0].Duration.Ticks = seconds * 30
	input.Request.Project.Clips[0].Range.End = *input.Request.Project.Assets[0].Duration
	arguments := []string{"-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", strconv.FormatInt(seconds, 10), "-c:v", "libx264", "-preset", "ultrafast", "-g", "15", "-bf", "0", "-c:a", "aac", input.Request.Project.Assets[0].Path}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, arguments...).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v; %s", err, output)
	}
	input.Request.Project.Assets[0].Streams = append(input.Request.Project.Assets[0].Streams, domain.Stream{Index: 1, Kind: domain.AudioStream, Codec: "aac"})
	input.Request.AudioStreams = []int{1}
	input.Profile.Speed = "veryfast"
	return ctx, tools, input
}

func TestQueueCancelAndRetryIntegration(t *testing.T) {
	ctx, tools, input := queueFixtureDuration(t, 8)
	input.Profile.Resolution = reencode.Resolution{Width: 1280, Height: 720}
	input.Profile.Speed = "fast"
	input.Request.Settings.FrameRate = &domain.Rational{Numerator: 60, Denominator: 1}
	original, err := os.ReadFile(input.Request.Project.Assets[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Run(input.Profile.VideoEncoder, func(t *testing.T) { testQueueEncoderLifecycle(t, tools, input, original) })
	if runtime.GOOS == "windows" {
		report, err := encodercaps.Detect(ctx, tools, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, support := range report.Encoders {
			if !support.Hardware {
				continue
			}
			t.Run(support.Name, func(t *testing.T) {
				if !support.Available {
					t.Skip(strings.Split(support.Reason, "\n")[0])
				}
				gpu := input
				gpu.Profile.VideoEncoder, gpu.Profile.Speed, gpu.Profile.RateControl, gpu.Profile.VideoKbps = support.Name, "balanced", reencode.AverageBitrate, 6000
				testQueueEncoderLifecycle(t, tools, gpu, original)
			})
		}
	}
	got, err := os.ReadFile(input.Request.Project.Assets[0].Path)
	if err != nil || sha256.Sum256(got) != sha256.Sum256(original) {
		t.Fatalf("queue lifecycle changed the source: %v", err)
	}
}

func queueRow(t *testing.T, m *Manager, id uint64) Row {
	t.Helper()
	for _, row := range m.Rows() {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("queue lost job %d", id)
	return Row{}
}

func testQueueEncoderLifecycle(t *testing.T, tools mediatools.Paths, input Input, source []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	input.Destination = filepath.Join(dir, "output.mp4")
	wake := make(chan struct{}, 1)
	var m *Manager
	var cancelFirst sync.Once
	var closeActive sync.Once
	var active atomic.Int32
	started := make(chan string, 16)
	m = newManager(Options{Wake: func() { signal(wake) }}, func(ctx context.Context, input Input, prepared *preparedCopy, update func(reencode.Update)) (string, error) {
		if active.Add(1) != 1 {
			t.Error("more than one real export was active")
		}
		defer active.Add(-1)
		started <- filepath.Base(input.Destination)
		return execute(ctx, tools, reencode.Resources{BufferedFrames: 64, Threads: 2}, input, prepared, func(progress reencode.Update) {
			update(progress)
			if progress.OutputTime > 0 && strings.HasPrefix(progress.Stage, "Encoding ") || progress.Stage == "Checking encoded timeline" {
				switch filepath.Base(input.Destination) {
				case "output.mp4":
					cancelFirst.Do(func() { t.Log("Cancelling at", progress.Stage); m.Cancel(m.Snapshot().RunningID) })
				case "shutdown.mp4":
					closeActive.Do(func() { t.Log("Closing at", progress.Stage); m.Close() })
				}
			}
		})
	})
	t.Cleanup(func() { m.Close(); <-m.Done() })
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	id, err := m.Add(input)
	if err != nil {
		t.Fatal(err)
	}
	cpu := input
	cpu.Profile = reencode.BuiltinProfiles()[1]
	cpu.Profile.Speed = "veryfast"
	cpu.Destination = filepath.Join(dir, "following-cpu.mp4")
	cpuID, err := m.Add(cpu)
	if err != nil {
		t.Fatal(err)
	}
	skipped := input
	skipped.Destination = filepath.Join(dir, "skipped.mp4")
	skippedID, err := m.Add(skipped)
	if err != nil || !m.Cancel(skippedID) {
		t.Fatalf("cancel pending job: %v", err)
	}
	m.Start()
	awaitQueue(t, wake, func() bool { state := m.Snapshot(); return !state.Enabled && state.RunningID == 0 })
	if queueRow(t, m, id).State != Cancelled || queueRow(t, m, skippedID).State != Cancelled || queueRow(t, m, cpuID).State != Completed || active.Load() != 0 {
		t.Fatalf("cancellation reached another job or slot remained active: %+v", m.Rows())
	}
	if _, err := os.Stat(input.Destination); !os.IsNotExist(err) {
		t.Fatalf("cancelled output was published: %v", err)
	}
	assertQueueWorkspacesRemoved(t, filepath.Dir(input.Destination))
	id, err = m.Retry(id)
	if err != nil {
		t.Fatal(err)
	}
	if copy, _ := m.CopyInput(id); !reflect.DeepEqual(copy, input) {
		t.Fatal("cancelled export retry changed its settings")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { state := m.Snapshot(); return !state.Enabled && state.RunningID == 0 })
	if queueRow(t, m, id).State != Completed || active.Load() != 0 {
		t.Fatal(m.Rows())
	}
	encoder, _ := encodercaps.Lookup(input.Profile.VideoEncoder)
	metadata, err := probe.Read(ctx, tools.FFprobe, input.Destination)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata.Streams) != 2 || metadata.Streams[0].Codec != encoder.Codec || metadata.Streams[0].Video == nil || metadata.Streams[0].Video.AverageFrameRate == nil || *metadata.Streams[0].Video.AverageFrameRate != *input.Request.Settings.FrameRate || metadata.Streams[1].Codec != "aac" {
		t.Fatalf("retry changed codec, FPS or audio: %+v", metadata.Streams)
	}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-nostdin", "-i", input.Destination, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("decode retry: %v; %s", err, output)
	}
	assertQueueWorkspacesRemoved(t, filepath.Dir(input.Destination))
	var order []string
	for len(started) > 0 {
		order = append(order, <-started)
	}
	if !reflect.DeepEqual(order, []string{"output.mp4", "following-cpu.mp4", "output.mp4"}) {
		t.Fatalf("jobs overlapped, ran out of order or a cancelled pending job ran: %v", order)
	}
	if _, err := os.Stat(skipped.Destination); !os.IsNotExist(err) {
		t.Fatalf("cancelled pending output: %v", err)
	}
	blocked := input
	blocked.Destination = filepath.Join(filepath.Dir(input.Destination), "existing.mp4")
	if err := os.WriteFile(blocked.Destination, []byte("preserve existing output"), 0600); err != nil {
		t.Fatal(err)
	}
	failed, err := m.Add(blocked)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled })
	if row := queueRow(t, m, failed); row.State != Failed || !strings.Contains(row.Error, "destination") {
		t.Fatal(row)
	}
	failed, err = m.Retry(failed)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled })
	if row := queueRow(t, m, failed); row.State != Failed || row.Error == "" {
		t.Fatal(row)
	}
	contents, _ := os.ReadFile(blocked.Destination)
	if string(contents) != "preserve existing output" {
		t.Fatal("retry replaced an existing destination")
	}
	broken := input
	broken.Request = input.Request.Clone()
	broken.Request.Project.Assets[0].Path = filepath.Join(dir, "repairable-source.mp4")
	broken.Destination = filepath.Join(dir, "repaired.mp4")
	if err := os.WriteFile(broken.Request.Project.Assets[0].Path, []byte("invalid test media"), 0600); err != nil {
		t.Fatal(err)
	}
	brokenID, err := m.Add(broken)
	if err != nil {
		t.Fatal(err)
	}
	cpu.Destination = filepath.Join(dir, "after-failure.mp4")
	cpuID, err = m.Add(cpu)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
	if row := queueRow(t, m, brokenID); row.State != Failed || row.Error == "" || queueRow(t, m, cpuID).State != Completed {
		t.Fatalf("failure blocked the following job or lost its diagnostic: %+v", m.Rows())
	}
	if _, err := os.Stat(broken.Destination); !os.IsNotExist(err) {
		t.Fatalf("failed output published: %v", err)
	}
	assertQueueWorkspacesRemoved(t, dir)
	if err := os.WriteFile(broken.Request.Project.Assets[0].Path, source, 0600); err != nil {
		t.Fatal(err)
	}
	brokenID, err = m.Retry(brokenID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, _ := m.CopyInput(brokenID); !reflect.DeepEqual(snapshot, broken) {
		t.Fatal("failed retry changed encoder or edits")
	}
	m.Start()
	awaitQueue(t, wake, func() bool { return !m.Snapshot().Enabled && m.Snapshot().RunningID == 0 })
	if queueRow(t, m, brokenID).State != Completed {
		t.Fatal(m.Rows())
	}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-nostdin", "-i", broken.Destination, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("decode repaired retry: %v; %s", err, output)
	}
	shutdown := input
	shutdown.Destination = filepath.Join(dir, "shutdown.mp4")
	shutdownID, err := m.Add(shutdown)
	if err != nil {
		t.Fatal(err)
	}
	cpu.Destination = filepath.Join(dir, "after-close.mp4")
	cpuID, err = m.Add(cpu)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	select {
	case <-m.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("queue did not finish active shutdown")
	}
	if !m.Snapshot().Closed || m.Snapshot().RunningID != 0 || active.Load() != 0 || queueRow(t, m, shutdownID).State != Cancelled || queueRow(t, m, cpuID).State != Pending {
		t.Fatalf("shutdown released or lost active work: %+v", m.Rows())
	}
	for _, path := range []string{shutdown.Destination, cpu.Destination} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("shutdown published output %q: %v", path, err)
		}
	}
	assertQueueWorkspacesRemoved(t, dir)
}

func assertQueueWorkspacesRemoved(t *testing.T, directory string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() && (strings.HasPrefix(entry.Name(), "video-editor-") || strings.HasPrefix(entry.Name(), ".video-editor-work-")) {
			t.Fatalf("export workspace was not removed: %s", entry.Name())
		}
	}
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

func TestQueueRestoredCollisionPoliciesIntegration(t *testing.T) {
	ctx, tools, input := queueFixture(t)
	dir := filepath.Dir(input.Destination)
	if err := os.WriteFile(input.Destination, []byte("preserve existing export"), 0600); err != nil {
		t.Fatal(err)
	}
	wake := make(chan struct{}, 1)
	options := Options{Path: filepath.Join(dir, "queue.json"), Tools: tools, Resources: reencode.Resources{BufferedFrames: 64, Threads: 2}, Wake: func() { signal(wake) }}
	m := New(options)
	t.Cleanup(func() { m.Close(); <-m.Done() })
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	for _, policy := range []exportfile.CollisionPolicy{exportfile.Rename, exportfile.Skip} {
		job := input
		job.Collision = policy
		if _, err := m.Add(job); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" {
		job := input
		job.Destination = filepath.Join(dir, "approved.mp4")
		job.Collision = exportfile.Overwrite
		if err := os.WriteFile(job.Destination, []byte("previously approved"), 0600); err != nil {
			t.Fatal(err)
		}
		var err error
		job.Replacement, err = exportfile.CaptureReplacement(ctx, job.Destination)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Add(job); err != nil {
			t.Fatal(err)
		}
	}
	m.Close()
	<-m.Done()
	m = New(options)
	awaitQueue(t, wake, func() bool { return m.Snapshot().Loaded })
	m.Start()
	awaitQueue(t, wake, func() bool { state := m.Snapshot(); return !state.Enabled && state.RunningID == 0 })
	rows := m.Rows()
	actual := filepath.Join(dir, "output (2).mp4")
	if len(rows) < 2 || rows[0].State != Completed || rows[0].OutputPath != actual || rows[1].State != Skipped || rows[1].OutputPath != "" {
		t.Fatalf("restored queue did not apply the saved policies: %+v", rows)
	}
	if data, err := os.ReadFile(input.Destination); err != nil || string(data) != "preserve existing export" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-nostdin", "-i", actual, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("renamed export did not decode: %v; %s", err, output)
	}
	if runtime.GOOS == "windows" {
		if len(rows) != 3 || rows[2].State != Failed || rows[2].OutputPath != "" {
			t.Fatalf("restored overwrite reused expired approval: %+v", rows)
		}
		if data, err := os.ReadFile(rows[2].Destination); err != nil || string(data) != "previously approved" {
			t.Fatalf("restored job modified the old destination: %q, %v", data, err)
		}
		retryPath := filepath.Join(dir, "retry.mp4")
		id, err := m.RetryTo(rows[2].ID, exportfile.Target{Path: retryPath, Policy: exportfile.Rename})
		if err != nil {
			t.Fatal(err)
		}
		m.Start()
		awaitQueue(t, wake, func() bool { state := m.Snapshot(); return !state.Enabled && state.RunningID == 0 })
		if row := queueRow(t, m, id); row.State != Completed || row.OutputPath != retryPath {
			t.Fatalf("retry destination was not applied: %+v", row)
		}
	}
}

func TestQueueOverwriteWithApprovedContentsIntegration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("safe overwrite is available on Windows")
	}
	ctx, tools, input := queueFixture(t)
	input.Request.Settings.Mode, input.Profile, input.CopyWholeSource = domain.StreamCopy, reencode.Profile{}, true
	input.Collision = exportfile.Overwrite
	const original = "previous export"
	if err := os.WriteFile(input.Destination, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	input.Replacement, err = exportfile.CaptureReplacement(ctx, input.Destination)
	if err != nil {
		t.Fatal(err)
	}
	wake := make(chan struct{}, 1)
	manager := New(Options{Tools: tools, Wake: func() { signal(wake) }})
	t.Cleanup(func() { manager.Close(); <-manager.Done() })
	awaitQueue(t, wake, func() bool { return manager.Snapshot().Loaded })
	id, err := manager.Add(input)
	if err != nil {
		t.Fatal(err)
	}
	manager.Start()
	awaitQueue(t, wake, func() bool { return !manager.Snapshot().Enabled && manager.Snapshot().RunningID == 0 })
	if row := queueRow(t, manager, id); row.State != Completed || row.OutputPath != input.Destination {
		t.Fatalf("unchanged approved destination could not be replaced: %+v", row)
	}
	if output, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-xerror", "-i", input.Destination, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("replaced export did not decode: %v; %s", err, output)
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
	if _, err := execute(ctx, tools, reencode.Resources{}, input, nil, update); err == nil || !strings.Contains(err.Error(), "changed since review") {
		t.Fatalf("changed source review: %v", err)
	}
	existing := []byte("valid existing destination")
	if err := os.WriteFile(input.Destination, existing, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(ctx, tools, reencode.Resources{}, input, &preparedCopy{trim: plan}, update); err == nil {
		t.Fatal("existing destination accepted")
	}
	got, _ := os.ReadFile(input.Destination)
	if string(got) != string(existing) {
		t.Fatal("existing output overwritten")
	}
}
