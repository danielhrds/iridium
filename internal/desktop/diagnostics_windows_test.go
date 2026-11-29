//go:build native_smoke

package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/diagnostics"
	"video-editor/internal/testmedia/require"
)

func TestDiagnosticsRecordsPreviewAndExportsJSON(t *testing.T) {
	t.Setenv("VIDEO_EDITOR_DIAGNOSTICS", "1")
	defer smokeFailGraphics("")
	path := silentTransportVideo(t, lifecycleVideo(t))
	var session *diagnostics.Recorder
	var sought, reopened, recovered bool
	phase := 0
	watchdog := time.AfterFunc(15*time.Second, func() { smokeWindow(7, 0, 0) })
	defer watchdog.Stop()
	err := RunVideo(VideoOptions{MediaPath: path, LibraryPath: require.MPV(t), FFprobePath: require.FFprobe(t), FFmpegPath: require.FFmpeg(t)}, func(v *Preview) {
		v.DrawEditor()
		session = v.diagnostic.session
		var buffer [diagnostics.Window]time.Duration
		switch phase {
		case 0:
			if v.controlsAvailable() && v.Seek(500*time.Millisecond) != 0 {
				v.diagnostic.open = true
				phase++
			}
		case 1:
			if session.Summary(diagnostics.SeekPresent, &buffer).Total > 0 {
				sought = true
				v.openVideo(path)
				phase++
			}
		case 2:
			if session.Summary(diagnostics.MediaReady, &buffer).Total >= 2 && v.controlsAvailable() {
				reopened = true
				smokeFailGraphics("Present")
				phase++
			}
		case 3:
			if v.controlsAvailable() && session.Counts().Resets >= 2 {
				recovered = true
				v.exit.approved = true
			}
		}
	})
	if err != nil || !sought || !reopened || !recovered {
		t.Fatalf("diagnostics seek=%t reopen=%t recovery=%t: %v", sought, reopened, recovered, err)
	}
	var buffer [diagnostics.Window]time.Duration
	if session.Summary(diagnostics.WindowReady, &buffer).Total != 1 ||
		session.Summary(diagnostics.Present, &buffer).Total == 0 || diagnostics.Active() != nil {
		t.Fatal("missing host measurements or recorder stayed active after shutdown")
	}
	destination := filepath.Join(t.TempDir(), "diagnostics.json")
	save := diagnosticSave{session: session}
	if err := save.write(context.Background(), destination); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(destination)
	var report diagnostics.Report
	if err != nil || json.Unmarshal(data, &report) != nil || report.Version != 1 || len(report.Stages) == 0 {
		t.Fatalf("invalid JSON report: %v", err)
	}
	if err := save.write(context.Background(), destination); err == nil {
		t.Fatal("diagnostics overwrote an existing report")
	}
}
