package reencode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
)

func TestSoftwareExportRejectsDamagedVideo(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	fixture, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=s=96x64:r=30", "-t", "4",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "15", "-bf", "0", "-movflags", "+faststart",
	}, OutputName: "intact.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	intact := fixture.OutputPath
	damaged := filepath.Join(workspace.Directory(), "damaged.mp4")
	intactHash := hashFile(t, intact)
	damageVideoPacket(t, ctx, tools.FFprobe, intact, damaged)
	damagedHash := hashFile(t, damaged)

	prepare := func(t *testing.T, source string, end int64, maxBytes *int64) *ExportPlan {
		t.Helper()
		request := planRequest(source)
		request.AudioStreams = nil
		request.Project.Assets[0].Streams = request.Project.Assets[0].Streams[:1]
		request.Project.Clips = request.Project.Clips[:1]
		request.Project.Clips[0].Range.End = nanosecondTimestamp(end)
		request.Settings.MaxBytes = maxBytes
		plan, err := Prepare(ctx, tools, request, BuiltinProfiles()[1], Resources{BufferedFrames: 128, Threads: 2})
		if err != nil {
			t.Fatalf("source metadata must remain usable for %q: %v", source, err)
		}
		return plan
	}
	const selectedEnd = 3_000_000_000
	control := prepare(t, intact, selectedEnd, nil)
	existing := filepath.Join(t.TempDir(), "intact export.mkv")
	result, err := Export(ctx, control, existing, nil)
	if err != nil || result.Path != existing || result.Bytes == 0 || result.Duration != time.Second {
		t.Fatalf("intact source did not export as expected: %+v, %v", result, err)
	}
	existingHash := hashFile(t, existing)

	for _, scenario := range []struct {
		name      string
		maxBytes  *int64
		overwrite bool
	}{
		{name: "new-destination"},
		{name: "size-limited", maxBytes: new(int64(500_000))},
		{name: "approved-overwrite", overwrite: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			target := exportfile.Target{}
			expectedFiles := 0
			if scenario.overwrite {
				if runtime.GOOS != "windows" {
					t.Skip("approved overwrite requires Windows")
				}
				target.Path, target.Policy = existing, exportfile.Overwrite
				approval, err := exportfile.CaptureReplacement(ctx, existing, damaged)
				if err != nil {
					t.Fatal(err)
				}
				target.Replacement = approval
				expectedFiles = 1
			} else {
				target.Path = filepath.Join(t.TempDir(), "export.mkv")
			}

			plan := prepare(t, damaged, selectedEnd, scenario.maxBytes)
			result, err := ExportTo(ctx, plan, target, nil)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || !strings.Contains(err.Error(), "analyze selected source") || !strings.Contains(err.Error(), "error while decoding") {
				t.Errorf("expected an FFmpeg source decoding error: %v", err)
			}
			if result.Path != "" || result.Bytes != 0 {
				t.Errorf("published an export from a damaged source: %+v", result)
			}
			if entries, err := os.ReadDir(filepath.Dir(target.Path)); err != nil || len(entries) != expectedFiles {
				t.Errorf("failed export left unexpected files: %v, %v", entries, err)
			}
		})
	}

	t.Run("selection-before-damage", func(t *testing.T) {
		plan := prepare(t, damaged, 2_200_000_000, nil)
		out := filepath.Join(t.TempDir(), "short export.mkv")
		if result, err := Export(ctx, plan, out, nil); err != nil || result.Path != out || result.Duration != 200*time.Millisecond {
			t.Fatalf("intact selection did not export: %+v, %v", result, err)
		}
	})
	if hashFile(t, existing) != existingHash || hashFile(t, intact) != intactHash || hashFile(t, damaged) != damagedHash {
		t.Fatal("export changed the existing destination or a source file")
	}
}

func damageVideoPacket(t *testing.T, ctx context.Context, ffprobe, source, damaged string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0", "-read_intervals", "2.5%+#1",
		"-show_entries", "packet=pts_time,pos,size", "-of", "json", source)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Packets []struct {
			Time     string `json:"pts_time"`
			Position int    `json:"pos,string"`
			Size     int    `json:"size,string"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(output, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Packets) != 1 || report.Packets[0].Time != "2.500000" {
		t.Fatalf("expected a video packet at 2.5 seconds: %s", output)
	}
	packet := report.Packets[0]
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if packet.Position <= 0 || packet.Size < 2 || packet.Position > len(data)-packet.Size {
		t.Fatalf("invalid packet byte range: %+v", packet)
	}
	// Damage the encoded picture while retaining the packet size, NAL header and MP4 index.
	clear(data[packet.Position+packet.Size/2 : packet.Position+packet.Size])
	if err := os.WriteFile(damaged, data, 0600); err != nil {
		t.Fatal(err)
	}
}
