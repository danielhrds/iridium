package reencode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/probe"
)

const cadenceFrameWidth, cadenceFrameHeight = 96, 64

type cadenceImage struct {
	at      time.Duration
	hash    [sha256.Size]byte
	flashes [2]bool
}

func cadenceSyncFixture(t *testing.T, ctx context.Context, workspace *ffmpeg.Workspace, executable string, rate int) string {
	t.Helper()
	video := fmt.Sprintf("nullsrc=s=%dx%d:r=%d,geq=lum='16+mod(73*N+17*X+29*Y,192)':cb=128:cr=128", cadenceFrameWidth, cadenceFrameHeight, rate)
	for zone, phase := range []int{rate * 3 / 10, rate * 4 / 10} {
		video += fmt.Sprintf(",drawbox=x=%d:y=0:w=16:h=16:color=white:t=fill:enable='between(mod(n,%d),%d,%d)'", zone*80, rate, phase, phase+1)
	}
	audio := func(frequency, sampleRate int, phase string) string {
		return fmt.Sprintf("aevalsrc='0.6*sin(2*PI*%d*t)*between(mod(t,1),%s,%s+0.04)':s=%d", frequency, phase, phase, sampleRate)
	}
	result, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{
		"-f", "lavfi", "-i", video,
		"-f", "lavfi", "-i", audio(1000, 48000, "0.3"),
		"-f", "lavfi", "-i", audio(2000, 44100, "0.4"),
		"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", "4", "-c:v", "ffv1", "-g", "1", "-threads", "2", "-c:a", "pcm_s16le", "-ac:a:1", "2",
	}, OutputName: fmt.Sprintf("cadence-%d.mkv", rate)})
	if err != nil {
		t.Fatal(err)
	}
	return result.OutputPath
}

func decodeCadenceImages(t *testing.T, ctx context.Context, workspace *ffmpeg.Workspace, executable, path, name string, times []time.Duration) []cadenceImage {
	t.Helper()
	result, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{
		"-v", "error", "-xerror", "-threads", "2", "-i", path, "-map", "0:v", "-an", "-vf", "format=gray", "-fps_mode:v", "passthrough", "-c:v", "rawvideo", "-threads:v", "2", "-f", "rawvideo",
	}, OutputName: name + ".gray"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(result.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	const pixels = cadenceFrameWidth * cadenceFrameHeight
	if len(data) != len(times)*pixels {
		t.Fatalf("decoded image count disagrees with ffprobe: bytes=%d, timestamps=%d", len(data), len(times))
	}
	images := make([]cadenceImage, len(times))
	for n, at := range times {
		frame := data[n*pixels : (n+1)*pixels]
		images[n] = cadenceImage{at: at, hash: sha256.Sum256(frame), flashes: [2]bool{frame[8*cadenceFrameWidth+8] > 240, frame[8*cadenceFrameWidth+88] > 240}}
	}
	return images
}

func decodeCadenceTones(t *testing.T, ctx context.Context, workspace *ffmpeg.Workspace, executable, path, name string, stream int, rate int64, samples int64) []time.Duration {
	t.Helper()
	result, err := workspace.Run(ctx, ffmpeg.Request{Executable: executable, Arguments: []string{
		"-v", "error", "-xerror", "-threads", "2", "-i", path, "-map", fmt.Sprintf("0:%d", stream), "-ac", "1", "-c:a", "pcm_s16le", "-f", "s16le",
	}, OutputName: fmt.Sprintf("%s-%d.pcm", name, stream)})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(result.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != samples*2 {
		t.Fatalf("decoded audio #%d has %d samples, expected %d", stream, len(data)/2, samples)
	}
	var onsets []time.Duration
	active := false
	const minimumToneRMS = 0.2
	for millisecond := int64(0); ; millisecond++ {
		start, end := millisecond*rate/1000, (millisecond+1)*rate/1000
		if end > samples {
			break
		}
		var energy float64
		for n := start; n < end; n++ {
			sample := float64(int16(binary.LittleEndian.Uint16(data[n*2:]))) / 32768
			energy += sample * sample
		}
		above := energy/float64(end-start) > minimumToneRMS*minimumToneRMS
		if above && !active {
			onsets = append(onsets, time.Duration(millisecond)*time.Millisecond)
		}
		active = above
	}
	return onsets
}

func assertCadenceSelection(t *testing.T, source, output []cadenceImage, clips []domain.Clip, rate int64, precision time.Duration) {
	t.Helper()
	var selected []cadenceImage
	var offset time.Duration
	for _, clip := range clips {
		start, end := time.Duration(clip.Range.Start.Ticks), time.Duration(clip.Range.End.Ticks)
		for _, image := range source {
			if image.at >= start && image.at < end {
				image.at += offset - start
				selected = append(selected, image)
			}
		}
		offset += end - start
	}
	if len(selected) == 0 || len(output) == 0 {
		t.Fatal("empty image selection")
	}
	indices := make(map[[sha256.Size]byte]int, len(selected))
	for index, image := range selected {
		if _, exists := indices[image.hash]; exists {
			t.Fatal("fixture must identify every selected source image independently")
		}
		indices[image.hash] = index
	}
	previous := -1
	for n, image := range output {
		index, exists := indices[image.hash]
		if !exists {
			t.Fatalf("frame #%d is not a selected source image; conversion interpolated or changed its pixels", n)
		}
		if index < previous || n == 0 && index != 0 || n == len(output)-1 && index != len(selected)-1 || rate == 0 && index != n {
			t.Fatalf("frame #%d maps to source image #%d after #%d; conversion changed selected boundaries/order", n, index, previous)
		}
		previous = index
	}
	var flashes [2][]time.Duration
	for n, image := range output {
		for zone, white := range image.flashes {
			if white && (n == 0 || !output[n-1].flashes[zone]) {
				flashes[zone] = append(flashes[zone], image.at)
			}
		}
	}
	for zone, phase := range []time.Duration{300 * time.Millisecond, 400 * time.Millisecond} {
		expected := cadencePulseTimes(clips, phase)
		if rate != 0 {
			for n, at := range expected {
				frame := (int64(at)*rate + int64(time.Second)/2) / int64(time.Second)
				expected[n] = time.Duration(frame) * time.Second / time.Duration(rate)
			}
		}
		assertCadenceMarkers(t, fmt.Sprintf("video zone %d", zone), flashes[zone], expected, precision)
	}
}

func cadencePulseTimes(clips []domain.Clip, phase time.Duration) []time.Duration {
	var times []time.Duration
	var offset time.Duration
	for _, clip := range clips {
		start, end := time.Duration(clip.Range.Start.Ticks), time.Duration(clip.Range.End.Ticks)
		for at := phase; at < end; at += time.Second {
			if at >= start {
				times = append(times, at-start+offset)
			}
		}
		offset += end - start
	}
	return times
}

func assertCadenceMarkers(t *testing.T, label string, actual, expected []time.Duration, precision time.Duration) {
	t.Helper()
	if len(actual) != len(expected) {
		t.Fatalf("%s has %d pulses, expected %d: %v", label, len(actual), len(expected), actual)
	}
	for n, at := range actual {
		if at < expected[n]-precision || at > expected[n]+precision {
			t.Errorf("%s pulse #%d at %s, expected %s (precision %s)", label, n, at, expected[n], precision)
		}
	}
}

func assertCadenceVideoDuration(t *testing.T, ctx context.Context, executable string, metadata probe.Metadata, expectedEnd time.Duration) {
	t.Helper()
	base := *metadata.Streams[0].TimeBase
	var end int64
	err := probe.ScanPackets(ctx, executable, metadata.Path, func(packet probe.Packet) error {
		if packet.Stream != 0 {
			return nil
		}
		if packet.PTS == nil || packet.Duration == nil || *packet.Duration <= 0 {
			return errors.New("video packet is missing its presentation interval")
		}
		end = max(end, *packet.PTS+*packet.Duration)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	nanos := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
	at, err := domain.RescaleTicks(end, base, nanos)
	if err != nil {
		t.Fatal(err)
	}
	precision, err := domain.RescaleTicks(1, base, nanos)
	if err != nil {
		t.Fatal(err)
	}
	if !nearTicks(at, int64(expectedEnd), precision+1) {
		t.Fatalf("video presentation ends at %s, expected %s", time.Duration(at), expectedEnd)
	}
}
