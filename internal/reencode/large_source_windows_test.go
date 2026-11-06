package reencode

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

const largeMP4FreeBoxSize = 4 << 30

func TestSoftwareExportReadsMP4Beyond4GiB(t *testing.T) {
	ctx, tools, workspace := integrationWorkspace(t)
	compact, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: []string{
		"-f", "lavfi", "-i", "testsrc2=s=96x64:r=30", "-t", "4",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "15", "-bf", "0", "-threads", "2",
		"-movflags", "+empty_moov+frag_keyframe+default_base_moof+skip_sidx+skip_trailer",
	}, OutputName: "compact.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(compact.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	firstFragment := firstMP4Fragment(t, data)
	var freeBox [16]byte
	binary.BigEndian.PutUint32(freeBox[:4], 1)
	copy(freeBox[4:8], "free")
	binary.BigEndian.PutUint64(freeBox[8:], largeMP4FreeBoxSize)
	prefix := append(bytes.Clone(data[:firstFragment]), freeBox[:]...)
	suffix := data[firstFragment:]
	suffixOffset := int64(firstFragment) + largeMP4FreeBoxSize
	source := filepath.Join(workspace.Directory(), "sparse.mp4")
	writeSparseMP4(t, source, prefix, suffix, suffixOffset)
	original, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	allocated := sparseAllocationBytes(t, source)
	if original.Size() != largeMP4FreeBoxSize+int64(len(data)) || allocated <= 0 || allocated > 8<<20 {
		t.Fatalf("fixture must exceed 4 GiB with small allocation: size=%d, allocated=%d", original.Size(), allocated)
	}

	metadata, err := probe.Read(ctx, tools.FFprobe, source)
	if err != nil || metadata.Size == nil || *metadata.Size != original.Size() ||
		metadata.Duration == nil || *metadata.Duration != 4*time.Second {
		t.Fatalf("unexpected sparse source metadata: %+v, %v", metadata, err)
	}
	positions, err := exec.CommandContext(ctx, tools.FFprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "packet=pos", "-of", "json", source).Output()
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Packets []struct {
			Position int64 `json:"pos,string"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(positions, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Packets) != 120 {
		t.Fatalf("expected 120 source video packets, got %d", len(report.Packets))
	}
	for _, packet := range report.Packets {
		if packet.Position <= suffixOffset || packet.Position >= original.Size() {
			t.Fatalf("video packet outside the high-offset media range: %d", packet.Position)
		}
	}

	request := planRequest(source)
	request.AudioStreams = nil
	request.Project.Assets[0].Streams = request.Project.Assets[0].Streams[:1]
	request.Project.Clips = request.Project.Clips[:1]
	request.Project.Clips[0].Range = domain.TimeRange{Start: nanosecondTimestamp(2_200_000_000), End: nanosecondTimestamp(2_800_000_000)}
	request.Settings.Container = domain.MP4
	profile := BuiltinProfiles()[1]
	profile.CRF, profile.Speed = 0, "ultrafast"
	plan, err := Prepare(ctx, tools, request, profile, Resources{BufferedFrames: 128, Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "selection.mp4")
	result, err := Export(ctx, plan, destination, nil)
	if err != nil || result.Path != destination || result.Duration != 600*time.Millisecond {
		t.Fatalf("high-offset selection did not export: %+v, %v", result, err)
	}

	decodedHash := func(path, name string, filters ...string) []byte {
		t.Helper()
		args := append([]string{"-v", "error", "-xerror", "-i", path, "-map", "0:v:0"}, filters...)
		args = append(args, "-pix_fmt", "yuv420p", "-fps_mode:v", "passthrough", "-c:v", "rawvideo", "-threads:v", "1", "-f", "hash", "-hash", "sha256")
		digest, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, Arguments: args, OutputName: name})
		if err != nil {
			t.Fatal(err)
		}
		hash, err := os.ReadFile(digest.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	want := decodedHash(compact.OutputPath, "expected.sha256", "-vf", "trim=start=2.2:end=2.8")
	if got := decodedHash(result.Path, "exported.sha256"); !bytes.Equal(got, want) {
		t.Fatal("exported frames differ from the selected frames in the compact source")
	}

	file, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(original, after) || after.Size() != original.Size() ||
		!after.ModTime().Equal(original.ModTime()) || sparseAllocationBytes(t, source) != allocated {
		t.Fatalf("sparse source identity, size, modification time or allocation changed: %v, %v", after, err)
	}
	// Check the written extents without reading the multi-gigabyte hole.
	for _, extent := range []struct {
		offset int64
		data   []byte
	}{{0, prefix}, {suffixOffset, suffix}} {
		actual := make([]byte, len(extent.data))
		if _, err := file.ReadAt(actual, extent.offset); err != nil || !bytes.Equal(actual, extent.data) {
			t.Fatalf("sparse source bytes changed at offset %d: %v", extent.offset, err)
		}
	}
	t.Logf("source=%d bytes, allocated=%d bytes, first video packet offset=%d, verified export=%d bytes",
		original.Size(), allocated, report.Packets[0].Position, result.Bytes)
}

func firstMP4Fragment(t *testing.T, data []byte) int {
	t.Helper()
	for offset := 0; offset+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[offset:]))
		if size < 8 || size > len(data)-offset {
			t.Fatalf("invalid fixture box size %d at %d", size, offset)
		}
		if string(data[offset+4:offset+8]) == "moof" {
			return offset
		}
		offset += size
	}
	t.Fatal("fixture has no video fragment")
	return 0
}

func writeSparseMP4(t *testing.T, path string, prefix, suffix []byte, suffixOffset int64) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	const (
		fsctlSetSparse       = 0x000900C4
		errorInvalidFunction = syscall.Errno(1)
		errorNotSupported    = syscall.Errno(50)
	)
	var returned uint32
	if err := syscall.DeviceIoControl(syscall.Handle(file.Fd()), fsctlSetSparse, nil, 0, nil, 0, &returned, nil); err != nil {
		if errors.Is(err, errorInvalidFunction) || errors.Is(err, errorNotSupported) {
			t.Skipf("test filesystem does not support sparse files: %v", err)
		}
		t.Fatal(err)
	}
	// Fragment offsets are relative to moof, so the free box can shift all fragments intact.
	if _, err := file.Write(prefix); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(suffix, suffixOffset); err != nil {
		t.Fatal(err)
	}
}

func sparseAllocationBytes(t *testing.T, path string) int64 {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	getSize := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")
	var high uint32
	low, _, err := getSize.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&high)))
	if uint32(low) == ^uint32(0) && err != syscall.Errno(0) {
		t.Fatal(err)
	}
	return int64(high)<<32 | int64(uint32(low))
}
