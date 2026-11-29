package reencode

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

type decodedFrame struct {
	stream        int
	pts, duration int64
}
type decodedStream struct {
	base, sar     domain.Rational
	kind          string
	rate          int64
	width, height int
}
type timelineReader struct {
	file    *os.File
	scanner *bufio.Scanner
	streams []decodedStream
	count   int
}

func timelineArguments(pixelFormat string) []string {
	return []string{"-fps_mode:v", "passthrough", "-enc_time_base:v", "filter", "-c:v", "wrapped_avframe", "-pix_fmt", pixelFormat, "-c:a", "pcm_s32le", "-f", "framecrc"}
}

func openTimeline(path string, count int) (*timelineReader, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 4096)
	return &timelineReader{file: file, scanner: scanner, streams: make([]decodedStream, count)}, nil
}

func (r *timelineReader) next(ctx context.Context) (decodedFrame, error) {
	for r.scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return decodedFrame{}, err
		}
		line := strings.TrimSpace(r.scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			var index int
			var key, value string
			if n, _ := fmt.Sscanf(line, "#%s %d: %s", &key, &index, &value); n != 3 {
				continue
			}
			if index < 0 || index >= len(r.streams) {
				return decodedFrame{}, errors.New("decoded timeline has unexpected streams")
			}
			stream := &r.streams[index]
			switch key {
			case "tb":
				if n, _ := fmt.Sscanf(value, "%d/%d", &stream.base.Numerator, &stream.base.Denominator); n != 2 || stream.base.Validate() != nil {
					return decodedFrame{}, errors.New("decoded timeline has invalid time base")
				}
			case "media_type":
				stream.kind = value
			case "sample_rate":
				rate, err := strconv.ParseInt(value, 10, 64)
				if err != nil || rate <= 0 {
					return decodedFrame{}, errors.New("decoded timeline has invalid sample rate")
				}
				stream.rate = rate
			case "dimensions":
				if n, _ := fmt.Sscanf(value, "%dx%d", &stream.width, &stream.height); n != 2 || stream.width <= 0 || stream.height <= 0 {
					return decodedFrame{}, errors.New("decoded timeline has invalid dimensions")
				}
			case "sar":
				if n, _ := fmt.Sscanf(value, "%d/%d", &stream.sar.Numerator, &stream.sar.Denominator); n != 2 || stream.sar.Numerator < 0 || stream.sar.Denominator <= 0 {
					return decodedFrame{}, errors.New("decoded timeline has invalid sample aspect ratio")
				}
			}
			continue
		}
		r.count++
		if r.count > 2_000_000 {
			return decodedFrame{}, errors.New("decoded timeline exceeds the 2,000,000-frame limit")
		}
		fields := strings.Split(line, ",")
		if len(fields) != 6 {
			return decodedFrame{}, errors.New("invalid decoded timeline row")
		}
		var values [5]int64
		for index := range values {
			n, err := strconv.ParseInt(strings.TrimSpace(fields[index]), 10, 64)
			if err != nil {
				return decodedFrame{}, err
			}
			values[index] = n
		}
		stream, pts, duration := values[0], values[2], values[3]
		if stream < 0 || stream >= int64(len(r.streams)) || r.streams[stream].base.Validate() != nil || duration <= 0 || pts > math.MaxInt64-duration || values[4] <= 0 {
			return decodedFrame{}, errors.New("decoded timeline has invalid frame fields")
		}
		return decodedFrame{stream: int(stream), pts: pts, duration: duration}, nil
	}
	if err := r.scanner.Err(); err != nil {
		return decodedFrame{}, err
	}
	return decodedFrame{}, io.EOF
}

type decodedBounds struct {
	seen                bool
	first, end, lastPTS time.Duration
	samples             int64
	count               int
}

func referenceVideoTiming(ctx context.Context, path string, streams int) (last, end domain.Timestamp, err error) {
	reader, err := openTimeline(path, streams)
	if err != nil {
		return last, end, err
	}
	defer func() { err = errors.Join(err, reader.file.Close()) }()
	for {
		frame, e := reader.next(ctx)
		if e == io.EOF {
			break
		}
		if e != nil {
			return last, end, e
		}
		if frame.stream != 0 {
			continue
		}
		end.Ticks = max(end.Ticks, frame.pts+frame.duration)
		end.TimeBase = reader.streams[0].base
		last = domain.Timestamp{Ticks: frame.pts, TimeBase: end.TimeBase}
	}
	if end.Ticks <= 0 {
		return last, end, errors.New("selected source pipeline produced no video duration")
	}
	return last, end, nil
}

func observeDecoded(bounds *decodedBounds, frame decodedFrame, stream decodedStream) error {
	start, err := domain.RescaleTicks(frame.pts, stream.base, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return err
	}
	end, err := domain.RescaleTicks(frame.pts+frame.duration, stream.base, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return err
	}
	if bounds.seen && time.Duration(start) < bounds.lastPTS {
		return errors.New("decoded timestamps do not increase")
	}
	if !bounds.seen {
		bounds.first, bounds.end = time.Duration(start), time.Duration(end)
	}
	bounds.first, bounds.end, bounds.lastPTS = min(bounds.first, time.Duration(start)), max(bounds.end, time.Duration(end)), time.Duration(start)
	bounds.seen = true
	bounds.count++
	if stream.kind == "audio" {
		if stream.rate <= 0 {
			return errors.New("decoded audio is missing its sample rate")
		}
		samples, err := domain.RescaleTicks(frame.duration, stream.base, domain.Rational{Numerator: 1, Denominator: stream.rate})
		if err != nil {
			return err
		}
		if samples <= 0 || bounds.samples > math.MaxInt64-samples {
			return domain.ErrTimeOverflow
		}
		bounds.samples += samples
	}
	return nil
}

func (p *ExportPlan) verify(ctx context.Context, referencePath, outputPath string, metadata probe.Metadata) (result Result, err error) {
	if len(metadata.Streams) != len(p.streams) {
		return result, errors.New("software output lost or added streams")
	}
	for index, stream := range metadata.Streams {
		expected := p.streams[index]
		if stream.Index != index || stream.Type != expected.Kind || stream.Codec != expected.OutputCodec || stream.TimeBase == nil {
			return result, errors.New("software output changed selected stream layout or codec")
		}
		if index == 0 {
			if p.plan.videoFilters != "" && stream.Video != nil && stream.Video.RotationCCW != nil && *stream.Video.RotationCCW != 0 {
				return result, errors.New("transformed output retained source rotation metadata")
			}
			if stream.Video == nil || stream.Video.PixelFormat != p.profile.PixelFormat {
				return result, errors.New("software output changed pixel format")
			}
			if p.plan.cadence != nil {
				for _, rate := range []*domain.Rational{stream.Video.NominalFrameRate, stream.Video.AverageFrameRate} {
					if rate == nil || *rate != p.plan.cadence.FrameRate {
						return result, errors.New("software output metadata does not match the selected frame rate")
					}
				}
			}
			for _, property := range [][3]string{{"transfer", p.video.ColorTransfer, stream.Video.ColorTransfer}, {"primaries", p.video.ColorPrimaries, stream.Video.ColorPrimaries}, {"space", p.video.ColorSpace, stream.Video.ColorSpace}, {"range", p.video.ColorRange, stream.Video.ColorRange}} {
				if property[1] != "" && property[1] != "unknown" && property[1] != property[2] {
					return result, fmt.Errorf("encoded video changed color %s: got %q, expected %q", property[0], property[2], property[1])
				}
			}
		} else if e := verifyAudioFormat(stream, expected); e != nil {
			return result, e
		}
	}
	reference, err := openTimeline(referencePath, len(p.streams))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, reference.file.Close()) }()
	expectedBounds := make([]decodedBounds, len(p.streams))
	for {
		frame, e := reference.next(ctx)
		if e == io.EOF {
			break
		}
		if e != nil {
			return result, e
		}
		if e = observeDecoded(&expectedBounds[frame.stream], frame, reference.streams[frame.stream]); e != nil {
			return result, e
		}
	}
	for _, bounds := range expectedBounds {
		if !bounds.seen {
			return result, errors.New("selected source pipeline produced an empty stream")
		}
	}
	if p.plan.cadence != nil && int64(expectedBounds[0].count) != p.plan.cadence.Frames {
		return result, errors.New("source conversion did not produce the planned frame count")
	}
	var videoReference *timelineReader
	if p.plan.cadence == nil {
		videoReference, err = openTimeline(referencePath, len(p.streams))
		if err != nil {
			return result, err
		}
		defer func() { err = errors.Join(err, videoReference.file.Close()) }()
	}
	output, err := openTimeline(outputPath, len(p.streams))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, output.file.Close()) }()
	actualBounds := make([]decodedBounds, len(p.streams))
	for {
		frame, e := output.next(ctx)
		if e == io.EOF {
			break
		}
		if e != nil {
			return result, e
		}
		stream := output.streams[frame.stream]
		if stream.kind != p.streams[frame.stream].Kind {
			return result, errors.New("decoded output changed stream order")
		}
		if frame.stream == 0 {
			var pts int64
			if p.plan.cadence != nil {
				pts, e = domain.RescaleTicks(int64(actualBounds[0].count), p.plan.cadence.frameTimeBase(), stream.base)
			} else {
				var expected decodedFrame
				for {
					expected, e = videoReference.next(ctx)
					if e != nil {
						return result, fmt.Errorf("software output contains unexpected video frames: %w", e)
					}
					if expected.stream == 0 {
						break
					}
				}
				pts, e = domain.RescaleTicks(expected.pts, videoReference.streams[0].base, stream.base)
			}
			if e != nil {
				return result, e
			}
			if !nearTicks(frame.pts, pts, 1) {
				return result, fmt.Errorf("encoded video frame #%d changed presentation time", actualBounds[0].count)
			}
		} else {
			if e := verifyAudioFrame(frame, stream, metadata.Streams[frame.stream], p.streams[frame.stream].SampleRate, actualBounds[frame.stream].samples); e != nil {
				return result, e
			}
		}
		if e := observeDecoded(&actualBounds[frame.stream], frame, stream); e != nil {
			return result, e
		}
	}
	if actualBounds[0].count != expectedBounds[0].count {
		return result, errors.New("software output lost video frames")
	}
	if output.streams[0].width != reference.streams[0].width || output.streams[0].height != reference.streams[0].height {
		return result, errors.New("software output changed displayed dimensions")
	}
	if !p.profile.Resolution.Source() && (output.streams[0].width != p.profile.Resolution.Width || output.streams[0].height != p.profile.Resolution.Height || output.streams[0].sar.Numerator != output.streams[0].sar.Denominator) {
		return result, errors.New("output changed output dimensions or square pixel aspect")
	}
	if reference.streams[0].sar.Numerator > 0 {
		actual := metadata.Streams[0].Video.SampleAspectRatio
		if actual == nil {
			return result, errors.New("software output lost the pixel aspect ratio")
		}
		order, e := (domain.Timestamp{Ticks: 1, TimeBase: *actual}).Compare(domain.Timestamp{Ticks: 1, TimeBase: reference.streams[0].sar})
		if e != nil || order != 0 {
			return result, errors.New("software output changed pixel aspect ratio")
		}
	}
	var expectedEnd, lastPTS time.Duration
	precision, err := domain.RescaleTicks(1, p.videoTimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	if err != nil {
		return result, err
	}
	for index, bounds := range actualBounds {
		if !bounds.seen {
			return result, errors.New("software output contains an empty stream")
		}
		expectedEnd = max(expectedEnd, expectedBounds[index].end)
		lastPTS = max(lastPTS, bounds.lastPTS)
		tick, e := domain.RescaleTicks(1, *metadata.Streams[index].TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if e != nil {
			return result, e
		}
		precision = max(precision, tick)
		if index > 0 {
			if bounds.samples != expectedBounds[index].samples {
				return result, fmt.Errorf("encoded audio #%d changed sample count: got %d, expected %d", index, bounds.samples, expectedBounds[index].samples)
			}
			result.AudioSamples = append(result.AudioSamples, bounds.samples)
		}
	}
	if precision > math.MaxInt64-int64(time.Microsecond) {
		return result, domain.ErrTimeOverflow
	}
	precision += int64(time.Microsecond)
	actualBounds[0].end, err = videoPresentationEnd(actualBounds[0], metadata.Streams[0], expectedBounds[0].end, time.Duration(precision))
	if err != nil {
		return result, err
	}
	first := actualBounds[0].first
	var end time.Duration
	for _, bounds := range actualBounds {
		first = min(first, bounds.first)
		end = max(end, bounds.end)
	}
	if !nearTicks(int64(end), int64(expectedEnd), precision) {
		return result, fmt.Errorf("decoded presentation ends at %s, expected %s", end, expectedEnd)
	}
	if err := p.verifyContainer(ctx, metadata, first, lastPTS, expectedBounds, time.Duration(precision), actualBounds[0].end-actualBounds[0].first); err != nil {
		return result, err
	}
	result.Duration = end
	result.ContainerDuration = *metadata.Duration
	result.VideoStart = actualBounds[0].first
	result.VideoEnd = actualBounds[0].end
	return result, nil
}

func videoPresentationEnd(decoded decodedBounds, stream probe.Stream, expected, precision time.Duration) (time.Duration, error) {
	if stream.DurationTS == nil {
		return decoded.end, nil
	}
	if stream.TimeBase == nil {
		return 0, errors.New("declared video duration has no time base")
	}
	if *stream.DurationTS <= 0 {
		return 0, errors.New("declared video duration must be positive")
	}
	clock := domain.Rational{Numerator: 1, Denominator: int64(time.Second)}
	start := domain.Timestamp{Ticks: int64(decoded.first), TimeBase: clock}
	if stream.StartPTS != nil {
		start = domain.Timestamp{Ticks: *stream.StartPTS, TimeBase: *stream.TimeBase}
	}
	declaredEnd, err := start.Add(domain.Timestamp{Ticks: *stream.DurationTS, TimeBase: *stream.TimeBase})
	if err != nil {
		return 0, err
	}
	end, err := domain.RescaleTicks(declaredEnd.Ticks, declaredEnd.TimeBase, clock)
	if err != nil {
		return 0, err
	}
	if time.Duration(end) <= decoded.lastPTS || !nearTicks(end, int64(expected), int64(precision)) {
		return 0, fmt.Errorf("declared video presentation ends at %s, expected %s", time.Duration(end), expected)
	}
	return time.Duration(end), nil
}

func (p *ExportPlan) verifyContainer(ctx context.Context, metadata probe.Metadata, first, last time.Duration, expected []decodedBounds, precision, videoDuration time.Duration) error {
	if metadata.Duration == nil || *metadata.Duration <= 0 {
		return errors.New("software output has no valid container duration")
	}
	offsets := make([]time.Duration, len(metadata.Streams))
	var end time.Duration
	for index, stream := range metadata.Streams {
		offset, err := containerTimestampOffset(p.plan.Container(), stream)
		if err != nil {
			return err
		}
		offsets[index] = offset
		if expected[index].end > time.Duration(math.MaxInt64)-offset {
			return domain.ErrTimeOverflow
		}
		end = max(end, expected[index].end+offset)
	}
	origin := first
	checkBitrate := p.plan.mode == domain.Reencode && p.plan.maxBytes == 0 && p.profile.RateControl == AverageBitrate
	var videoBytes int64
	if err := probe.ScanPackets(ctx, p.tools.FFprobe, metadata.Path, func(packet probe.Packet) error {
		if packet.Stream < 0 || packet.Stream >= len(metadata.Streams) || packet.PTS == nil {
			return errors.New("software output has incomplete packet timing")
		}
		pts, err := domain.RescaleTicks(*packet.PTS, *metadata.Streams[packet.Stream].TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
		if err != nil {
			return err
		}
		origin = min(origin, time.Duration(pts))
		if pts > math.MaxInt64-int64(offsets[packet.Stream]) {
			return domain.ErrTimeOverflow
		}
		last = max(last, time.Duration(pts)+offsets[packet.Stream])
		if checkBitrate {
			return countVideoPacketBytes(&videoBytes, packet)
		}
		return nil
	}); err != nil {
		return err
	}
	var start time.Duration
	if metadata.StartTime != nil {
		start = *metadata.StartTime
	}
	if !withinTicks(int64(start), int64(origin), int64(first), int64(precision)) {
		return errors.New("container origin is inconsistent with its presentation timeline")
	}
	declaredEnd := *metadata.Duration
	if p.plan.Container() == domain.MP4 {
		if start > time.Duration(math.MaxInt64)-*metadata.Duration {
			return domain.ErrTimeOverflow
		}
		declaredEnd += start
	}
	if !withinTicks(int64(declaredEnd), int64(last), int64(end), int64(precision)) {
		return fmt.Errorf("container presentation ends at %s, expected between %s and %s", declaredEnd, last, end)
	}
	if checkBitrate {
		return verifyAverageVideoBitrate(videoBytes, videoDuration, p.profile.VideoKbps)
	}
	return nil
}

func containerTimestampOffset(container domain.Container, stream probe.Stream) (time.Duration, error) {
	if container != domain.MKV || stream.Audio == nil || stream.InitialPadding == 0 {
		return 0, nil
	}
	if stream.Audio.SampleRate == nil || *stream.Audio.SampleRate <= 0 || stream.TimeBase == nil {
		return 0, errors.New("audio codec delay has incomplete timing information")
	}
	ticks, err := domain.RescaleTicks(stream.InitialPadding, domain.Rational{Numerator: 1, Denominator: *stream.Audio.SampleRate}, *stream.TimeBase)
	if err != nil {
		return 0, err
	}
	nanoseconds, err := domain.RescaleTicks(ticks, *stream.TimeBase, domain.Rational{Numerator: 1, Denominator: int64(time.Second)})
	return time.Duration(nanoseconds), err
}

func withinTicks(value, lower, upper, tolerance int64) bool {
	return (value >= lower || nearTicks(value, lower, tolerance)) && (value <= upper || nearTicks(value, upper, tolerance))
}

func nearTicks(a, b, tolerance int64) bool {
	if a > b {
		return uint64(a)-uint64(b) <= uint64(tolerance)
	}
	return uint64(b)-uint64(a) <= uint64(tolerance)
}
