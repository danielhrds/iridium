package cut

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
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

func TestCutInspectionIntegration(t *testing.T) {
	tools := mediatools.Paths{FFmpeg: os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"), FFprobe: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH")}
	if tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Skip("set VIDEO_EDITOR_FFMPEG_PATH and VIDEO_EDITOR_FFPROBE_PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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
		result, err := w.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: name})
		if err != nil {
			t.Fatalf("generate %s: %v", name, err)
		}
		return result.OutputPath
	}
	inspect := func(path string, r Request) Report {
		t.Helper()
		r.Path = path
		before := hashMedia(t, path)
		start := time.Now()
		report, err := Inspect(ctx, tools, r)
		if err != nil {
			t.Fatal(err)
		}
		if before != hashMedia(t, path) {
			t.Fatal("analysis modified source media")
		}
		t.Logf("%s %s: %s, %d packets, %s; %+v", filepath.Base(path), r.Settings.Container, report.Verdict, report.Packets, time.Since(start), report.Ranges)
		return report
	}
	closed := generate("closed espaço 試験.mp4", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-t", "6", "-an", "-c:v", "libx264", "-preset", "veryfast", "-g", "60", "-bf", "2", "-sc_threshold", "0", "-threads", "2")
	for _, format := range []domain.Container{domain.MP4, domain.MKV} {
		r := testRequest(2*time.Second, 4*time.Second)
		r.Settings.Container = format
		got := inspect(closed, r)
		if got.Verdict != Candidate || !got.Ranges[0].In.AccessVerified || !got.Ranges[0].Out.PacketAligned {
			t.Fatalf("closed IDR bounds rejected: %+v", got)
		}
	}
	r := testRequest(2300*time.Millisecond, 3700*time.Millisecond)
	got := inspect(closed, r)
	if got.Verdict != Adjustment || *got.Ranges[0].In.Previous != 2*time.Second || *got.Ranges[0].In.Next != 4*time.Second || got.Ranges[0].In.Requested != 2300*time.Millisecond {
		t.Fatalf("incorrect guidance: %+v", got)
	}
	r = testRequest(4*time.Second, 6*time.Second)
	r.Ranges = append(r.Ranges, testRequest(0, 2*time.Second).Ranges...)
	if got = inspect(closed, r); got.Verdict != Candidate || got.Ranges[0].In.Requested != 4*time.Second {
		t.Fatalf("multiple ordered ranges: %+v", got)
	}
	open := generate("open-gop.mp4", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-t", "6", "-an", "-c:v", "libx264", "-preset", "veryfast", "-x264-params", "open-gop=1:keyint=60:min-keyint=60:scenecut=0", "-threads", "2")
	if got = inspect(open, testRequest(2*time.Second, 4*time.Second)); got.Verdict != Unknown {
		t.Fatalf("non-IDR open GOP accepted: %+v", got)
	}
	audio := generate("two-audio.mp4", "-i", closed, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "6", "-c:v", "copy", "-c:a", "aac")
	r = testRequest(2*time.Second, 4*time.Second)
	r.AudioStreams = []int{1, 2}
	if got = inspect(audio, r); got.Verdict != Adjustment || len(got.Ranges[0].Reasons) != 4 {
		t.Fatalf("independent audio bounds ignored: %+v", got)
	}
	ffv1 := generate("ffv1.mkv", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-t", "2", "-an", "-c:v", "ffv1", "-threads", "2")
	if got = inspect(ffv1, testRequest(0, 2*time.Second)); got.Verdict != Unknown {
		t.Fatalf("unverified FFV1 access was accepted: %+v", got)
	}
	unsupported := generate("raw.avi", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-t", "2", "-an", "-c:v", "rawvideo", "-pix_fmt", "yuv420p", "-threads", "2")
	if got = inspect(unsupported, testRequest(0, 2*time.Second)); got.Verdict != Blocked || !strings.Contains(strings.Join(got.Reasons, " "), "Container preflight failed") {
		t.Fatalf("incompatible MP4 accepted: %+v", got)
	}
	offset := generate("offset.mp4", "-i", closed, "-c", "copy", "-output_ts_offset", "5")
	if got = inspect(offset, testRequest(0, 2*time.Second)); got.Verdict != Candidate {
		t.Fatalf("nonzero media origin: %+v", got)
	}
	vfr := generate("variable.mp4", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=30", "-t", "4", "-vf", "select='lt(n,30)+not(mod(n,2))'", "-fps_mode", "vfr", "-an", "-c:v", "libx264", "-g", "30", "-sc_threshold", "0", "-threads", "2")
	metadata, err := probe.Read(ctx, tools.FFprobe, vfr)
	if err != nil {
		t.Fatal(err)
	}
	r = testRequest(1100*time.Millisecond, 2900*time.Millisecond)
	got = inspect(vfr, r)
	if got.Verdict != Adjustment || metadata.Streams[0].Video.NominalFrameRate == nil || metadata.Streams[0].Video.AverageFrameRate == nil || *metadata.Streams[0].Video.NominalFrameRate == *metadata.Streams[0].Video.AverageFrameRate {
		t.Fatalf("VFR was not exercised: %+v", got)
	}
	cancelled, stop := context.WithCancel(ctx)
	err = probe.ScanPackets(cancelled, tools.FFprobe, closed, func(probe.Packet) error { stop(); return context.Canceled })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("packet cancellation lost: %v", err)
	}
	broken := filepath.Join(w.Directory(), "broken.mp4")
	if err = os.WriteFile(broken, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	r = testRequest(0, time.Second)
	r.Path = broken
	if _, err = Inspect(ctx, tools, r); err == nil {
		t.Fatal("malformed media accepted")
	}
	if path := os.Getenv("VIDEO_EDITOR_CUT_OBS"); path != "" {
		r = testRequest(0, time.Second)
		r.Settings.Container = domain.MKV
		got = inspect(path, r)
		if len(got.Ranges) != 1 || got.Ranges[0].In.Previous == nil || *got.Ranges[0].In.Previous != 0 || !got.Ranges[0].In.AccessVerified {
			t.Fatalf("OBS AV1 access not checked: %+v", got)
		}
		r = testRequest(0, *got.Ranges[0].Out.Next)
		r.Settings.Container = domain.MKV
		if got = inspect(path, r); got.Verdict != Candidate {
			t.Fatalf("OBS AV1 keyframe range: %+v", got)
		}
	}
}

func hashMedia(t *testing.T, path string) [32]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var result [32]byte
	copy(result[:], h.Sum(nil))
	return result
}
