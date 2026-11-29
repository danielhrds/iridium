package proxy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
	"video-editor/internal/source"
)

const recipeVersion = 2

var ErrEncoder = errors.New("proxy encoder failed")

type Request struct {
	Directory string
	After     string
	Limit     int64
	GOP       int
	Source    probe.Metadata
	Tools     mediatools.Paths
}

type Offer struct {
	Encoder  string
	Reason   string
	Estimate int64
	Free     int64
	Limit    int64
	Duration time.Duration
	Cached   *Lease
	request  Request
	sourceID string
	key      string
}

func (o Offer) NeedsSpace() bool { return o.Estimate > min(o.Limit, o.Free) }

type recipe struct {
	encoder, codec string
	gop, qp        int
}

func recipes(gop int) [4]recipe {
	return [4]recipe{{"hevc_amf", "hevc", gop, 32}, {"hevc_nvenc", "hevc", gop, 32}, {"libx265", "hevc", gop, 32}, {"libx264", "h264", 15, 29}}
}

// Supported reports whether source meets the container-independent constraints
// for on-demand preview proxy generation.
func Supported(source probe.Metadata) bool {
	_, err := mainVideo(source)
	return err == nil
}

func mainVideo(source probe.Metadata) (probe.Stream, error) {
	var video probe.Stream
	for i, stream := range source.Streams {
		if i != stream.Index {
			return video, errors.New("proxy requires contiguous audio and video stream indices")
		}
		switch {
		case stream.Video != nil && !stream.Video.AttachedPicture && video.Video == nil:
			video = stream
		case stream.Audio != nil:
		default:
			return video, errors.New("proxy generation supports one video stream and its audio tracks")
		}
	}
	if video.Video == nil || video.TimeBase == nil || video.TimeBase.Validate() != nil || video.TimeBase.Denominator > math.MaxInt32 || video.Video.Width < 2 || video.Video.Height < 2 {
		return video, errors.New("proxy source has no supported video geometry or time base")
	}
	switch video.Video.PixelFormat {
	case "yuv420p", "yuv420p10le":
	default:
		return video, errors.New("proxy generation requires 8-bit or 10-bit 4:2:0 video")
	}
	if source.Duration == nil || *source.Duration <= 0 {
		return video, errors.New("proxy generation requires a known duration")
	}
	return video, nil
}

func key(sourceID, version string, gop int, r recipe) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%d|%s|%d|%d", recipeVersion, sourceID, version, gop, r.encoder, r.gop, r.qp))))
}

func Prepare(ctx context.Context, request Request) (Offer, error) {
	video, err := mainVideo(request.Source)
	if err != nil {
		return Offer{}, err
	}
	if request.GOP != 8 && request.GOP != 15 || request.Limit <= 0 || !filepath.IsAbs(request.Source.Path) {
		return Offer{}, errors.New("invalid proxy request")
	}
	tool, err := mediatools.DiscoverFFmpeg(ctx, request.Tools.FFmpeg)
	if err != nil {
		return Offer{}, err
	}
	prober, err := mediatools.DiscoverFFprobe(ctx, request.Tools.FFprobe)
	if err != nil {
		return Offer{}, err
	}
	request.Tools = mediatools.Paths{FFmpeg: tool.Path, FFprobe: prober.Path}
	id, err := source.FileIdentity(ctx, request.Source.Path)
	if err != nil {
		return Offer{}, err
	}
	lock, err := lockCache(request.Directory)
	if err != nil {
		return Offer{}, err
	}
	defer lock.Close()
	cache, err := sweep(ctx, request.Directory, request.Limit, false)
	if err != nil {
		return Offer{}, err
	}
	available, err := freeBytes(request.Directory)
	if err != nil {
		return Offer{}, err
	}
	offer := Offer{Free: available + cache.Used - cache.InUse, Limit: request.Limit, Duration: *request.Source.Duration, request: request, sourceID: id}
	ordered := recipes(request.GOP)
	availableRecipes := ordered[:]
	if request.After != "" {
		for index, candidate := range ordered {
			if candidate.encoder == request.After {
				availableRecipes = ordered[index+1:]
				break
			}
		}
	}
	for _, r := range availableRecipes {
		cacheKey := key(id, tool.Version, request.GOP, r)
		file := filepath.Join(request.Directory, cacheKey+".mp4")
		lease, err := takeLease(file, r.encoder)
		if err == nil {
			offer.Encoder, offer.key, offer.Cached = r.encoder, cacheKey, lease
			return offer, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return Offer{}, err
		}
	}
	encoders, err := mediatools.Encoders(ctx, tool.Path)
	if err != nil {
		return Offer{}, err
	}
	compiled := make(map[string]bool, len(encoders))
	for _, encoder := range encoders {
		compiled[encoder.Name] = true
	}
	var failures error
	for _, r := range availableRecipes {
		if !compiled[r.encoder] {
			continue
		}
		size, err := estimate(ctx, request, video, r)
		if err != nil {
			if ctx.Err() != nil {
				return Offer{}, ctx.Err()
			}
			failures = errors.Join(failures, fmt.Errorf("%s: %w", r.encoder, err))
			continue
		}
		if failures != nil {
			offer.Reason = failures.Error()
		}
		offer.Encoder, offer.Estimate = r.encoder, size
		offer.key = key(id, tool.Version, request.GOP, r)
		return offer, nil
	}
	return Offer{}, errors.Join(errors.New("no available encoder could generate this proxy"), failures)
}

func arguments(source probe.Metadata, video probe.Stream, r recipe, start, length time.Duration, limit int64) []string {
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-threads", "4", "-noautorotate"}
	if length > 0 {
		args = append(args, "-ss", seconds(start))
	} else {
		args = append(args, "-copyts")
	}
	args = append(args, "-i", source.Path)
	for _, stream := range source.Streams {
		args = append(args, "-map", fmt.Sprintf("0:%d", stream.Index))
	}
	if length > 0 {
		args = append(args, "-t", seconds(length))
	}
	pixel := video.Video.PixelFormat
	if pixel == "yuv420p10le" && (r.encoder == "hevc_amf" || r.encoder == "hevc_nvenc") {
		pixel = "p010le"
	}
	args = append(args, "-c:v", r.encoder, "-pix_fmt", pixel, "-threads:v", "4", "-c:a", "copy",
		"-g", strconv.Itoa(r.gop), "-bf", "0", "-fps_mode:v", "passthrough", "-enc_time_base:v",
		fmt.Sprintf("%d:%d", video.TimeBase.Numerator, video.TimeBase.Denominator),
		"-video_track_timescale", strconv.FormatInt(video.TimeBase.Denominator, 10), "-avoid_negative_ts", "disabled")
	if r.codec == "hevc" {
		args = append(args, "-tag:v", "hvc1")
	}
	colors := video.Video
	if !unspecified(colors.ColorRange) {
		args = append(args, "-color_range", colors.ColorRange)
	}
	for _, tag := range []struct{ option, value string }{
		{"-colorspace", colors.ColorSpace},
		{"-color_primaries", colors.ColorPrimaries},
		{"-color_trc", colors.ColorTransfer},
	} {
		if !unspecified(tag.value) {
			args = append(args, tag.option, tag.value)
		}
	}
	qp := strconv.Itoa(r.qp)
	switch r.encoder {
	case "hevc_amf":
		args = append(args, "-quality", "speed", "-rc", "cqp", "-qp_i", qp, "-qp_p", qp, "-gops_per_idr", "1", "-forced_idr", "1")
	case "hevc_nvenc":
		args = append(args, "-preset", "p1", "-rc", "constqp", "-qp", qp, "-forced-idr", "1", "-no-scenecut", "1", "-strict_gop", "1")
	case "libx265":
		args = append(args, "-preset", "ultrafast", "-x265-params", fmt.Sprintf("qp=%d:keyint=%d:min-keyint=%d:scenecut=0:open-gop=0:bframes=0:pools=4:frame-threads=2:log-level=error", r.qp, r.gop, r.gop))
	case "libx264":
		args = append(args, "-preset", "veryfast", "-qp", qp, "-sc_threshold", "0", "-keyint_min", strconv.Itoa(r.gop))
	}
	if r.encoder == "hevc_amf" || r.encoder == "hevc_nvenc" {
		args = append(args, "-force_key_frames", fmt.Sprintf("expr:gte(n,n_forced*%d)", r.gop))
	}
	return append(args, "-fs", strconv.FormatInt(limit, 10), "-f", "mp4")
}

func seconds(t time.Duration) string { return strconv.FormatFloat(t.Seconds(), 'f', 9, 64) }

func unspecified(value string) bool {
	return value == "" || value == "unknown" || value == "unspecified"
}
func sameColorTag(a, b string) bool { return a == b || unspecified(a) && unspecified(b) }

func matchVideo(source, result probe.Stream, codec string) error {
	if result.Video == nil || result.Codec != codec || result.Index != source.Index || result.TimeBase == nil ||
		result.TimeBase.Numerator != 1 || result.TimeBase.Denominator != source.TimeBase.Denominator {
		return errors.New("proxy video codec, layout or time base changed")
	}
	a, b := source.Video, result.Video
	want, err := a.Geometry()
	got, gotErr := b.Geometry()
	if err != nil || gotErr != nil || want != got || a.PixelFormat != b.PixelFormat {
		return errors.New("proxy geometry or pixel format changed")
	}
	if !sameColorTag(a.ColorSpace, b.ColorSpace) || !sameColorTag(a.ColorPrimaries, b.ColorPrimaries) ||
		!sameColorTag(a.ColorTransfer, b.ColorTransfer) ||
		(!sameColorTag(a.ColorRange, b.ColorRange) && !(unspecified(a.ColorRange) && b.ColorRange == "tv")) {
		return fmt.Errorf("proxy color metadata changed (matrix %q → %q, range %q → %q, primaries %q → %q, transfer %q → %q)",
			a.ColorSpace, b.ColorSpace, a.ColorRange, b.ColorRange, a.ColorPrimaries, b.ColorPrimaries, a.ColorTransfer, b.ColorTransfer)
	}
	return nil
}

func estimate(parent context.Context, request Request, video probe.Stream, r recipe) (int64, error) {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	space, err := ffmpeg.NewWorkspace("")
	if err != nil {
		return 0, err
	}
	defer space.Close()
	duration := *request.Source.Duration
	length := min(2*time.Second, duration)
	var bytes int64
	samples := 3
	if duration <= 6*time.Second {
		samples = 1
		length = duration
	}
	for i := range samples {
		start := (duration - length) / 4 * time.Duration(i+1)
		if samples == 1 {
			start = 0
		}
		result, err := space.Run(ctx, ffmpeg.Request{Executable: request.Tools.FFmpeg, Arguments: arguments(request.Source, video, r, start, length, 96<<20), OutputName: fmt.Sprintf("sample-%d.mp4", i)})
		if err != nil {
			return 0, err
		}
		m, err := probe.Read(ctx, request.Tools.FFprobe, result.OutputPath)
		if err != nil {
			return 0, err
		}
		if len(m.Streams) != len(request.Source.Streams) {
			return 0, errors.New("proxy sample stream layout changed")
		}
		target := m.Streams[video.Index]
		if err := matchVideo(video, target, r.codec); err != nil {
			return 0, err
		}
		if _, err := inspectVideoPackets(ctx, request.Tools.FFprobe, result.OutputPath, *target.TimeBase, r.gop); err != nil {
			return 0, err
		}
		info, err := os.Stat(result.OutputPath)
		if err != nil {
			return 0, err
		}
		bytes += info.Size()
	}
	projected := float64(bytes) * float64(duration) / float64(length) / float64(samples) * 1.10
	if projected >= float64(math.MaxInt64) {
		return 0, errors.New("proxy estimate exceeds supported size")
	}
	return int64(math.Ceil(projected)), nil
}

func Generate(ctx context.Context, offer Offer, updates func(ffmpeg.Progress)) (lease *Lease, err error) {
	request := offer.request
	if offer.Estimate <= 0 || offer.key == "" {
		return nil, errors.New("confirm a proxy estimate first")
	}
	video, err := mainVideo(request.Source)
	if err != nil {
		return nil, err
	}
	var selected recipe
	for _, r := range recipes(request.GOP) {
		if r.encoder == offer.Encoder {
			selected = r
			break
		}
	}
	if selected.encoder == "" {
		return nil, errors.New("invalid proxy encoder")
	}
	lock, err := lockCache(request.Directory)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	id, err := source.FileIdentity(ctx, request.Source.Path)
	if err != nil {
		return nil, err
	}
	if id != offer.sourceID {
		return nil, errors.New("source changed since proxy confirmation")
	}
	final := filepath.Join(request.Directory, offer.key+".mp4")
	if lease, err := takeLease(final, selected.encoder); err == nil {
		return lease, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	free, err := freeBytes(request.Directory)
	if err != nil {
		return nil, err
	}
	current, err := sweep(ctx, request.Directory, request.Limit, false)
	if err != nil {
		return nil, err
	}
	reserve := max(0, offer.Estimate-free)
	cache, err := sweep(ctx, request.Directory, min(request.Limit-offer.Estimate, current.Used-reserve), false)
	if err != nil {
		return nil, err
	}
	free, err = freeBytes(request.Directory)
	if err != nil {
		return nil, err
	}
	remaining := min(free, request.Limit-cache.Used)
	if offer.Estimate > remaining {
		return nil, fmt.Errorf("estimated proxy needs %d MiB and %d MiB are available; adjust the cache limit or free disk space", offer.Estimate>>20, max(0, remaining)>>20)
	}

	space, err := ffmpeg.NewWorkspace(request.Directory)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := space.Close(); closeErr != nil {
			lease.Close()
			lease = nil
			err = errors.Join(err, closeErr)
		}
	}()
	if updates != nil {
		finish, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-finish:
					return
				case p, ok := <-space.Updates():
					if !ok {
						return
					}
					updates(p)
				}
			}
		}()
		defer func() { close(finish); <-done }()
	}
	// FFmpeg's size limit is approximate. Leave room for its last packet and MP4 index.
	const muxMargin = 4 << 20
	if remaining <= muxMargin {
		return nil, errors.New("insufficient space for the proxy container")
	}
	result, err := space.Run(ctx, ffmpeg.Request{Executable: request.Tools.FFmpeg, Arguments: arguments(request.Source, video, selected, 0, 0, remaining-muxMargin), OutputName: "proxy.mp4"})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%s): %w", ErrEncoder, selected.encoder, err)
	}
	m, err := probe.Read(ctx, request.Tools.FFprobe, result.OutputPath)
	if err != nil {
		return nil, err
	}
	if len(m.Streams) != len(request.Source.Streams) {
		return nil, errors.New("proxy stream layout changed")
	}
	target := m.Streams[video.Index]
	if err := matchVideo(video, target, selected.codec); err != nil {
		return nil, err
	}
	a, err := inspectVideoPackets(ctx, request.Tools.FFprobe, request.Source.Path, *video.TimeBase, 0)
	if err != nil {
		return nil, err
	}
	b, err := inspectVideoPackets(ctx, request.Tools.FFprobe, result.OutputPath, *target.TimeBase, selected.gop)
	if err != nil {
		return nil, err
	}
	if a != b {
		return nil, errors.New("proxy is incomplete or video frame timestamps changed")
	}
	sourceAudioTB := make(map[int]probe.Rational)
	proxyAudioTB := make(map[int]probe.Rational)
	audioCount := 0
	for _, stream := range request.Source.Streams {
		if stream.Audio != nil {
			audioCount++
		}
	}
	sameSampleRate := func(a, b *int64) bool {
		if a == nil || b == nil {
			return a == b
		}
		return *a == *b
	}
	for _, stream := range request.Source.Streams {
		if stream.Audio == nil {
			continue
		}
		output := m.Streams[stream.Index]
		if output.Audio == nil || output.Codec != stream.Codec || output.TimeBase == nil || stream.TimeBase == nil ||
			output.TimeBase.Validate() != nil || stream.TimeBase.Validate() != nil ||
			!sameSampleRate(output.Audio.SampleRate, stream.Audio.SampleRate) || output.Audio.Channels != stream.Audio.Channels ||
			(audioCount > 1 && output.Default != stream.Default) {
			return nil, errors.New("proxy audio stream layout changed")
		}
		sourceAudioTB[stream.Index] = *stream.TimeBase
		proxyAudioTB[output.Index] = *output.TimeBase
	}
	if len(sourceAudioTB) > 0 {
		if err := verifyAudioPackets(ctx, request.Tools.FFprobe, request.Source.Path, result.OutputPath, sourceAudioTB, proxyAudioTB); err != nil {
			return nil, err
		}
	}
	id, err = source.FileIdentity(ctx, request.Source.Path)
	if err != nil {
		return nil, err
	}
	if id != offer.sourceID {
		return nil, errors.New("source changed since proxy confirmation")
	}
	info, err := os.Stat(result.OutputPath)
	if err != nil {
		return nil, err
	}
	if info.Size() > remaining {
		return nil, errors.New("proxy exceeded the available cache space")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := exportfile.Publish(result.OutputPath, final); err != nil {
		return nil, err
	}
	return takeLease(final, selected.encoder)
}
