//go:build native_smoke

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	"video-editor/internal/cut"
	"video-editor/internal/preferences"
	"video-editor/internal/probe"
	"video-editor/internal/testmedia/require"
)

func TestProxyPreviewAndExportOriginal(t *testing.T) {
	tools := require.Tools(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "original.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if log, err := exec.CommandContext(ctx, tools.FFmpeg, "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=60", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-t", "4", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "120", "-bf", "2",
		"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv", "-c:a", "aac",
		"-video_track_timescale", "15360", input).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v, %s", err, log)
	}
	cache := filepath.Join(dir, "cache")
	h := newPreviewHarnessOptions(t, VideoOptions{MediaPath: input, ProxyCachePath: cache})
	v := h.v
	h.after = v.drawProxyConfirmation
	v.project.startPaused = true
	h.wait(func() bool {
		return v.controlsAvailable() && v.state.Paused && v.state.Decoder != "" && !v.Source().Loading && v.selection.rangeValue.ready()
	})
	originalSoftwareDecode := v.softwareDecodedPreview()
	h.move(v.Seek(time.Second), v.frames)
	sourceGeneration := v.Source().Generation
	v.prepareProxy()
	h.waitFor(40*time.Second, func() bool { return v.proxy.task == nil })
	if v.proxy.offer == nil || v.proxy.offer.Estimate <= 0 {
		t.Fatalf("no confirmation: %s", v.proxy.status)
	}
	t.Logf("first offer %s. Fallback diagnostic: %s", v.proxy.offer.Encoder, v.proxy.offer.Reason)
	v.generateProxy()
	if v.proxy.task == nil {
		t.Fatalf("generation was rejected: %s", v.proxy.status)
	}
	v.proxy.task.cancel()
	h.waitFor(12*time.Second, func() bool { return v.proxy.task == nil })
	if v.proxy.using || v.proxy.lease != nil || v.proxy.status != "Proxy operation cancelled." {
		t.Fatalf("cancel left proxy state: %+v", v.proxy)
	}
	if entries, _ := os.ReadDir(cache); len(entries) != 1 {
		t.Fatalf("cancel left cache artifacts: %v", entries)
	}
	v.prepareProxyAfter("hevc_nvenc")
	h.waitFor(40*time.Second, func() bool { return v.proxy.task == nil })
	if v.proxy.offer == nil || v.proxy.offer.Encoder != "libx265" ||
		!strings.Contains(v.proxy.estimate, "CPU / HEVC (libx265)") {
		t.Fatalf("no explicit CPU HEVC offer: %s (%s)", v.proxy.status, v.proxy.estimate)
	}
	v.generateProxy()
	if !strings.Contains(v.proxy.status, "CPU / HEVC (libx265)") {
		t.Fatalf("CPU encoder missing from progress: %s", v.proxy.status)
	}
	h.waitFor(60*time.Second, func() bool { return v.proxy.task == nil && v.proxy.restore == nil })
	if !v.proxy.using || v.proxy.lease == nil {
		t.Fatalf("proxy failed: %s", v.proxy.status)
	}
	proxyPath := v.proxy.lease.Path
	proxyMetadata, err := probe.Read(ctx, tools.FFprobe, proxyPath)
	if err != nil || len(proxyMetadata.Streams) == 0 || proxyMetadata.Streams[0].Codec != "hevc" {
		t.Fatalf("expected a generated HEVC proxy: %+v, %v", proxyMetadata, err)
	}
	t.Logf("proxy %s, decoder %s", v.proxy.lease.Encoder, v.state.Decoder)
	if !v.state.Paused || absTime(v.state.Position-time.Second) > 20*time.Millisecond || v.width != 640 || v.height != 360 {
		t.Fatalf("restored preview mismatch: %+v, %dx%d", v.state, v.width, v.height)
	}
	if v.Source().Path != input || v.Source().Generation != sourceGeneration {
		t.Fatal("proxy replaced the original project source")
	}
	v.encoding.initialize()
	request, err := v.encodeRequest(true)
	if err != nil || len(request.Project.Assets) == 0 || request.Project.Assets[0].Path != input {
		t.Fatalf("re-encode request did not use the original: %+v, %v", request, err)
	}
	copyRequest, ok := v.cutRequest()
	if !ok || copyRequest.Path != input {
		t.Fatalf("stream-copy request did not use the original: %+v", copyRequest)
	}
	plan, err := cut.PrepareTrim(ctx, tools, copyRequest)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "export.mp4")
	if _, err := cut.ExportTrim(ctx, tools, plan, output, false, nil); err != nil {
		t.Fatal(err)
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, output)
	if err != nil || metadata.Streams[0].Codec != "h264" || metadata.Streams[0].ExtradataHash != v.Source().Metadata.Streams[0].ExtradataHash {
		t.Fatalf("export did not retain the original stream: %+v, %v", metadata, err)
	}
	v.useProxy(false)
	h.wait(func() bool { return v.proxy.restore == nil && v.controlsAvailable() })
	if v.proxy.using || !v.state.Paused || absTime(v.state.Position-time.Second) > 20*time.Millisecond {
		t.Fatal("return to original lost the playhead")
	}
	t.Setenv("VIDEO_EDITOR_TEST_SOFTWARE_DECODE_PATH", proxyPath)
	v.useProxy(true)
	h.wait(func() bool { return v.proxy.restore == nil && v.controlsAvailable() })
	if v.state.Decoder != "no" || !v.softwareDecodedPreview() ||
		v.proxy.popup || imgui.IsPopupOpenStrV("", imgui.PopupFlagsAnyPopup) {
		t.Fatalf("expected nonmodal CPU warning for the HEVC proxy, decoder=%q", v.state.Decoder)
	}
	t.Log("HEVC proxy showed the CPU warning with hardware decoding disabled")
	v.useProxy(false)
	h.wait(func() bool { return v.proxy.restore == nil && v.controlsAvailable() })
	if v.softwareDecodedPreview() != originalSoftwareDecode {
		t.Fatal("return to original showed a stale CPU warning")
	}
	v.useProxy(true)
	h.wait(func() bool { return v.proxy.restore == nil && v.controlsAvailable() })
	v.clearProxyCache()
	h.wait(func() bool { return v.proxy.task == nil })
	if _, err := os.Stat(proxyPath); err != nil {
		t.Fatal("clear removed the active proxy", err)
	}
	settings := v.proxy.settings
	settings.Profile = preferences.ProxyResponsive
	v.changeProxySettings(settings)
	h.wait(func() bool { return v.proxy.restore == nil && v.controlsAvailable() })
	if v.proxy.using || v.proxy.lease != nil {
		t.Fatal("the old profile remained active")
	}
	v.prepareProxy()
	h.waitFor(40*time.Second, func() bool { return v.proxy.task == nil })
	if v.proxy.offer == nil {
		t.Fatalf("old profile was reused: %s", v.proxy.status)
	}
}
