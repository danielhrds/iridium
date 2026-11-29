package proxy

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/probe"
	"video-editor/internal/source"
	"video-editor/internal/testmedia/require"
)

func TestProxySourceIdentityTracksFileVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.mp4")
	replacement := filepath.Join(dir, "replacement.mp4")
	initialTime := time.Unix(1_700_000_000, 0)
	write := func(path string, modified time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	identity := func(path string) string {
		t.Helper()
		id, err := source.FileIdentity(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	write(path, initialTime)
	original := identity(path)
	if identity(path) != original {
		t.Fatal("reading file metadata changed the identity")
	}
	later := initialTime.Add(time.Hour)
	write(path, later)
	modified := identity(path)
	if modified == original {
		t.Fatal("a new modification date reused the identity")
	}
	write(replacement, later)
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if identity(path) == modified {
		t.Fatal("a different file with the same path, size and modification time reused the identity")
	}
}

func TestProxyPacketTimelineMatchesPresentationOrder(t *testing.T) {
	const frames = 630
	source := func(visit func(string) error) error {
		if err := visit("pts=-1|dts=-1|flags=_D_"); err != nil {
			return err
		}
		// B-frames can be demuxed after a frame with a later PTS.
		for start := 0; start < frames; start += 3 {
			for _, tick := range []int{start, start + 2, start + 1} {
				if err := visit(fmt.Sprintf("pts=%d|dts=N/A|flags=___", tick)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	proxy := func(change string) func(func(string) error) error {
		return func(visit func(string) error) error {
			for tick := range frames {
				if change == "missing" && tick == 50 {
					continue
				}
				pts, dts, flags := tick*2, tick*2, "___"
				if tick%15 == 0 {
					flags = "K__"
				}
				if tick == 45 {
					switch change {
					case "gop":
						flags = "___"
					case "reordered":
						dts--
					}
				}
				if err := visit(fmt.Sprintf("pts=%d|dts=%d|flags=%s", pts, dts, flags)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	before, err := videoPacketTimeline(probe.Rational{Numerator: 2, Denominator: 120}, 0, source)
	if err != nil || before.Count != frames {
		t.Fatalf("source timeline: %+v, %v", before, err)
	}
	timeBase := probe.Rational{Numerator: 1, Denominator: 120}
	after, err := videoPacketTimeline(timeBase, 15, proxy(""))
	if err != nil || before != after {
		t.Fatalf("proxy timeline: %+v, %v", after, err)
	}
	missing, err := videoPacketTimeline(timeBase, 0, proxy("missing"))
	if err != nil || before == missing {
		t.Fatalf("a missing packet was not caught by timeline comparison: %+v, %v", missing, err)
	}
	for _, change := range []string{"gop", "reordered"} {
		if _, err := videoPacketTimeline(timeBase, 15, proxy(change)); err == nil {
			t.Errorf("accepted proxy with %s problem", change)
		}
	}
}

func TestProxyAudioPacketComparisonAcrossTimeBases(t *testing.T) {
	mkvTB := map[int]probe.Rational{1: {Numerator: 1, Denominator: 1000}}
	mp4TB := map[int]probe.Rational{1: {Numerator: 1, Denominator: 48000}}
	fromSlice := func(packets []audioPacket) func() (audioPacket, bool, error) {
		i := 0
		return func() (audioPacket, bool, error) {
			if i >= len(packets) {
				return audioPacket{}, false, nil
			}
			p := packets[i]
			i++
			return p, true, nil
		}
	}

	mkvPackets := []audioPacket{
		{streamIndex: 1, pts: -21, dts: -21, hasDTS: true, duration: 21, hasDuration: true, dataHash: "SHA256:aaa"},
		{streamIndex: 1, pts: 0, dts: 0, hasDTS: true, duration: 21, hasDuration: true, dataHash: "SHA256:bbb"},
		{streamIndex: 1, pts: 21, dts: 21, hasDTS: true, duration: 21, hasDuration: true, dataHash: "SHA256:ccc"},
		{streamIndex: 1, pts: 43, dts: 43, hasDTS: true, duration: 21, hasDuration: true, dataHash: "SHA256:ddd"},
	}
	mp4Packets := []audioPacket{
		{streamIndex: 1, pts: -1008, dts: -1008, hasDTS: true, duration: 1024, hasDuration: true, dataHash: "SHA256:aaa"},
		{streamIndex: 1, pts: 16, dts: 16, hasDTS: true, duration: 1016, hasDuration: true, dataHash: "SHA256:bbb"},
		{streamIndex: 1, pts: 1032, dts: 1032, hasDTS: true, duration: 1024, hasDuration: true, dataHash: "SHA256:ccc"},
		{streamIndex: 1, pts: 2056, dts: 2056, hasDTS: true, duration: 1024, hasDuration: true, dataHash: "SHA256:ddd"},
	}
	if err := compareAudioPackets(mkvTB, mp4TB, fromSlice(mkvPackets), fromSlice(mp4Packets)); err != nil {
		t.Fatalf("rejected MKV-to-MP4 audio timestamps within 1 tick: %v", err)
	}

	// Drift beyond 1 tick of the coarser (1/1000) time base must be rejected.
	drifted := append([]audioPacket(nil), mp4Packets...)
	drifted[2].pts = 1032 + 48 // 22.5 ms vs 21 ms -> 1.5 ms > 1 ms
	if err := compareAudioPackets(mkvTB, mp4TB, fromSlice(mkvPackets), fromSlice(drifted)); err == nil {
		t.Fatal("accepted MKV-to-MP4 audio timestamp drift beyond 1 tick")
	}

	// Identical time bases still require exact tick equality.
	offByOne := append([]audioPacket(nil), mp4Packets...)
	offByOne[1].pts++
	if err := compareAudioPackets(mp4TB, mp4TB, fromSlice(mp4Packets), fromSlice(offByOne)); err == nil {
		t.Fatal("accepted 1-tick drift when time bases are identical")
	}

	// Payload mismatch and missing packet must be rejected.
	alteredHash := append([]audioPacket(nil), mp4Packets...)
	alteredHash[0].dataHash = "SHA256:zzz"
	if err := compareAudioPackets(mkvTB, mp4TB, fromSlice(mkvPackets), fromSlice(alteredHash)); err == nil {
		t.Fatal("accepted altered audio payload hash")
	}
	if err := compareAudioPackets(mkvTB, mp4TB, fromSlice(mkvPackets), fromSlice(mp4Packets[:len(mp4Packets)-1])); err == nil {
		t.Fatal("accepted missing audio packet")
	}
}

func TestProxyGenerateFromMKVSource(t *testing.T) {
	tools := require.Tools(t)
	for _, tc := range []struct {
		name        string
		audioTracks int
	}{
		{name: "single-audio", audioTracks: 1},
		{name: "dual-audio", audioTracks: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "obs-recording.mkv")
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			args := []string{"-v", "error", "-nostdin",
				"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=60",
				"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
			if tc.audioTracks == 2 {
				args = append(args, "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
					"-map", "0:v:0", "-map", "1:a:0", "-map", "2:a:0",
					"-disposition:a:0", "default", "-disposition:a:1", "0")
			}
			args = append(args, "-t", "3", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "120", "-bf", "2",
				"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv",
				"-c:a", "aac", "-b:a", "128k", input)
			if log, err := exec.CommandContext(ctx, tools.FFmpeg, args...).CombinedOutput(); err != nil {
				t.Fatalf("create MKV fixture: %v; %s", err, log)
			}
			meta, err := probe.Read(ctx, tools.FFprobe, input)
			if err != nil {
				t.Fatal(err)
			}
			if len(meta.Streams) != 1+tc.audioTracks || meta.Streams[1].Audio == nil || meta.Streams[1].TimeBase == nil ||
				*meta.Streams[1].TimeBase != (probe.Rational{Numerator: 1, Denominator: 1000}) {
				t.Fatalf("expected MKV audio stream with 1/1000 time base, got: %+v", meta.Streams)
			}
			offer, err := Prepare(ctx, Request{
				Directory: filepath.Join(dir, "cache"),
				Limit:     512 << 20,
				GOP:       15,
				Source:    meta,
				Tools:     tools,
			})
			if err != nil {
				t.Fatalf("prepare MKV proxy: %v", err)
			}
			lease, err := Generate(ctx, offer, nil)
			if err != nil {
				t.Fatalf("generate MKV proxy: %v", err)
			}
			defer lease.Close()
			outMeta, err := probe.Read(ctx, tools.FFprobe, lease.Path)
			if err != nil {
				t.Fatal(err)
			}
			if len(outMeta.Streams) != 1+tc.audioTracks || outMeta.Streams[0].Video == nil || outMeta.Streams[1].Audio == nil ||
				outMeta.Streams[1].TimeBase == nil || outMeta.Streams[1].TimeBase.Denominator != 48000 {
				t.Fatalf("unexpected proxy streams from MKV: %+v", outMeta.Streams)
			}
		})
	}
}
