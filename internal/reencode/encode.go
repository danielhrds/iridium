package reencode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"video-editor/internal/cut"
	"video-editor/internal/diagnostics"
	"video-editor/internal/domain"
	"video-editor/internal/exportfile"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

type Resources struct{ BufferedFrames, Threads int }

type StreamMapping struct {
	SourceIndex, OutputIndex       int
	Kind, SourceCodec, OutputCodec string
	SampleRate                     int64
	Channels                       int
	Layout, Title, Language        string
}

type ExportPlan struct {
	plan          Plan
	profile       Profile
	resources     Resources
	tools         mediatools.Paths
	identity      os.FileInfo
	external      map[string]os.FileInfo
	streams       []StreamMapping
	video         probe.Video
	videoTimeBase domain.Rational
	copyVideo     *cut.CopyPlan
}

type Update struct {
	Stage      string
	OutputTime time.Duration
	Bytes      int64
}
type Result struct {
	Path                 string
	Bytes                int64
	Attempts             int
	Duration             time.Duration
	ContainerDuration    time.Duration
	VideoStart, VideoEnd time.Duration
	AudioSamples         []int64
}

func (p *ExportPlan) Timeline() Plan           { return p.plan }
func (p *ExportPlan) Profile() Profile         { return p.profile }
func (p *ExportPlan) Streams() []StreamMapping { return slices.Clone(p.streams) }

func Prepare(parent context.Context, tools mediatools.Paths, request domain.ExportRequest, profile Profile, resources Resources) (*ExportPlan, error) {
	parent = diagnostics.WithExport(parent, "direct", profile.VideoEncoder)
	defer diagnostics.BeginExportStage(parent, diagnostics.ExportPrepare).End()
	if err := profile.ValidateExport(request.Settings, request.AudioCount() > 0); err != nil {
		return nil, err
	}
	if request.Settings.Mode == domain.Reencode && profile.Hardware() && runtime.GOOS != "windows" {
		return nil, errors.New("GPU export is supported on Windows")
	}
	if resources.Threads < 1 || resources.Threads > 256 {
		return nil, errors.New("software export requires 1–256 threads")
	}
	plan, err := buildPlan(request, resources.BufferedFrames)
	if err != nil {
		return nil, err
	}
	if plan.mode == domain.Reencode && plan.cadence == nil && profile.VideoEncoder == "av1_amf" && plan.videoInputCount() > 1 {
		return nil, errAMFSourceCadence
	}
	plan.strictDecoding = request.Settings.Mode == domain.Reencode && !profile.Hardware()
	identity, err := os.Stat(plan.InputPath())
	if err != nil {
		return nil, err
	}
	if !identity.Mode().IsRegular() {
		return nil, errors.New("software export requires a regular source file")
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	report, err := mediatools.Inspect(ctx, tools)
	if err != nil {
		return nil, err
	}
	encoders := []string{"wrapped_avframe", "pcm_s32le"}
	if request.Settings.Mode != domain.Hybrid {
		encoders = append(encoders, profile.VideoEncoder)
	}
	for _, name := range encoders {
		if !hasCapability(report.Capabilities.Encoders, name) {
			return nil, fmt.Errorf("required encoder %s is unavailable", name)
		}
	}
	format := "mp4"
	if plan.Container() == domain.MKV {
		format = "matroska"
	}
	if !hasCapability(report.Capabilities.Muxers, format) {
		return nil, fmt.Errorf("required muxer %s is unavailable", format)
	}
	metadata, err := probe.Read(ctx, report.FFprobe.Path, plan.InputPath())
	if err != nil {
		return nil, err
	}
	if metadata.Duration == nil {
		return nil, errors.New("software export requires a known source duration")
	}
	for _, clip := range request.Project.Clips {
		if err := clip.Range.Validate(domain.Timestamp{Ticks: int64(*metadata.Duration), TimeBase: domain.Rational{Numerator: 1, Denominator: int64(time.Second)}}); err != nil {
			return nil, err
		}
	}
	p := &ExportPlan{plan: plan, profile: profile, resources: resources, tools: mediatools.Paths{FFmpeg: report.FFmpeg.Path, FFprobe: report.FFprobe.Path}, identity: identity}
	var rates []int64
	if request.AudioCount() > 0 {
		if !hasCapability(report.Capabilities.Encoders, profile.AudioEncoder) {
			return nil, fmt.Errorf("required %s audio encoder is unavailable", profile.AudioName())
		}
		if profile.AudioEncoder == "aac" {
			rates, err = mediatools.EncoderSampleRates(ctx, p.tools.FFmpeg, profile.AudioEncoder)
			if err != nil {
				return nil, err
			}
		}
	}
	for slot, index := range append([]int{request.VideoStream}, request.AudioStreams...) {
		var source *probe.Stream
		for n := range metadata.Streams {
			if metadata.Streams[n].Index == index {
				source = &metadata.Streams[n]
				break
			}
		}
		if source == nil {
			return nil, fmt.Errorf("selected source stream #%d is missing", index)
		}
		mapping := StreamMapping{SourceIndex: index, OutputIndex: slot, Kind: source.Type, SourceCodec: source.Codec, Title: source.Title, Language: source.Language}
		if slot == 0 {
			if source.Video == nil || source.Video.AttachedPicture {
				return nil, errors.New("selected stream is not playable video")
			}
			p.video = *source.Video
			if source.TimeBase == nil {
				return nil, errors.New("source video is missing its time base")
			}
			p.videoTimeBase = *source.TimeBase
			if request.Settings.Mode != domain.Hybrid && (source.Video.Width <= 0 || source.Video.Height <= 0 || !request.Settings.Video.Active() && profile.Resolution.Source() && (source.Video.Width%2 != 0 || source.Video.Height%2 != 0)) {
				return nil, errors.New("source-sized 4:2:0 output requires even source dimensions; select an output resolution to resize")
			}
			if request.Settings.Mode != domain.Hybrid && (!slices.Contains([]string{"yuv420p", "nv12"}, source.Video.PixelFormat) || source.Video.ColorTransfer == "smpte2084" || source.Video.ColorTransfer == "arib-std-b67") {
				return nil, errors.New("initial software profiles support 8-bit 4:2:0 SDR sources")
			}
			if request.Settings.Mode != domain.Hybrid && !request.Settings.Video.Active() && profile.VideoEncoder == "libx265" && profile.Resolution.Source() && min(source.Video.Width, source.Video.Height) < 16 {
				return nil, errors.New("HEVC requires dimensions of at least 16 pixels")
			}
			mapping.OutputCodec = profile.videoCodec()
			if request.Settings.Mode == domain.Hybrid {
				mapping.OutputCodec = source.Codec
			}
		} else if err := describeAudio(&mapping, source.Audio, profile.AudioEncoder, rates, request.Settings.Audio); err != nil {
			return nil, err
		}
		p.streams = append(p.streams, mapping)
	}
	if err := p.prepareExternalAudio(ctx, &request, rates, metadata); err != nil {
		return nil, err
	}
	if err := p.prepareAudioOutput(request.Settings.Audio, rates); err != nil {
		return nil, err
	}
	if request.Settings.Mode == domain.Hybrid {
		if err := p.prepareCopiedVideo(ctx, request, *metadata.Duration); err != nil {
			return nil, err
		}
	}
	if err := p.prepareVideoTransform(request.Settings.Video); err != nil {
		return nil, err
	}
	preserveNominalRate := profile.Backend() == "AMD AMF" && p.plan.cadence == nil
	if err := p.plan.configureFilters(request, p.videoTimeBase, p.frameRateHint(), p.video.ColorRange == "pc", preserveNominalRate); err != nil {
		return nil, err
	}
	if request.Settings.Mode != domain.Hybrid {
		p.preserveVideoColor()
	}
	if err := p.checkSource(); err != nil {
		return nil, err
	}
	if plan.maxBytes > 0 {
		if p.frameRateHint() == nil {
			return nil, errors.New("size-controlled encoding requires a known source frame rate; select an output FPS")
		}
		budget, err := p.SizeBudget(plan.maxBytes)
		if err != nil {
			return nil, err
		}
		p.profile.RateControl, p.profile.VideoKbps = AverageBitrate, budget.VideoKbps
	}
	return p, nil
}

func hasCapability(values []mediatools.Capability, name string) bool {
	for _, value := range values {
		if value.Name == name {
			return true
		}
	}
	return false
}

func (p *ExportPlan) checkSource() error {
	if !sameSource(p.plan.InputPath(), p.identity) {
		return errors.New("source changed since preparing software export")
	}
	for path, identity := range p.external {
		if !sameSource(path, identity) {
			return fmt.Errorf("imported audio changed since preparing software export: %s", path)
		}
	}
	return nil
}

func sameSource(path string, identity os.FileInfo) bool {
	current, err := os.Stat(path)
	return err == nil && os.SameFile(identity, current) && current.Size() == identity.Size() && current.ModTime().Equal(identity.ModTime())
}

func Export(parent context.Context, p *ExportPlan, destination string, notify func(Update)) (Result, error) {
	return ExportTo(parent, p, exportfile.Target{Path: destination}, notify)
}

func ExportTo(parent context.Context, p *ExportPlan, target exportfile.Target, notify func(Update)) (result Result, err error) {
	if p == nil {
		return result, errors.New("prepare software export first")
	}
	parent = diagnostics.WithExport(parent, "direct", p.profile.VideoEncoder)
	defer diagnostics.BeginExportStage(parent, diagnostics.ExportTotal).End()
	if err := p.checkSource(); err != nil {
		return result, err
	}
	var sources []string
	if target.Replacement != nil {
		sources = append(sources, p.plan.InputPath())
		for path := range p.external {
			sources = append(sources, path)
		}
	}
	target, err = target.Check("."+string(p.plan.Container()), sources...)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	if p.copyVideo != nil {
		return p.exportHybrid(ctx, target, sources, notify)
	}
	if p.profile.Hardware() {
		return p.exportHardware(ctx, target, sources, notify)
	}
	directory := filepath.Dir(target.Path)
	referenceWorkspace, err := ffmpeg.NewWorkspaceContext(ctx, directory)
	if err != nil {
		return result, err
	}
	closeWorkspace := func(workspace *ffmpeg.Workspace) { err = errors.Join(err, workspace.Close()) }
	defer closeWorkspace(referenceWorkspace)
	reference, err := p.readReference(ctx, referenceWorkspace, notify)
	if err != nil {
		return result, fmt.Errorf("analyze selected source: %w", err)
	}
	profile := p.profile
	var budget BitrateBudget
	if p.plan.maxBytes > 0 {
		_, end, err := referenceVideoTiming(ctx, reference.OutputPath, len(p.streams))
		if err != nil {
			return result, err
		}
		budget, err = p.sizeBudgetForVideoDuration(p.plan.maxBytes, end)
		if err != nil {
			return result, err
		}
		profile.VideoKbps = budget.VideoKbps
	}
	for attempt := 1; attempt <= maxEncodingAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if err := p.checkSource(); err != nil {
			return Result{}, err
		}
		workspace, err := ffmpeg.NewWorkspaceContext(ctx, directory)
		if err != nil {
			return Result{}, err
		}
		defer closeWorkspace(workspace)
		attemptNotify := notify
		if attempt > 1 && notify != nil {
			attemptNotify = func(update Update) {
				update.Stage = fmt.Sprintf("Retry %d/%d: %s", attempt, maxEncodingAttempts, update.Stage)
				notify(update)
			}
		}
		statsPath, err := filepath.Rel(workspace.Directory(), filepath.Join(referenceWorkspace.Directory(), "video-stats"))
		if err != nil {
			return Result{}, err
		}
		attemptCtx := diagnostics.WithAttempt(ctx, attempt)
		encoded, err := p.encodeAttempt(attemptCtx, workspace, profile, filepath.ToSlash(statsPath), attemptNotify)
		if err != nil {
			return Result{}, err
		}
		output := encoded.OutputPath
		var info os.FileInfo
		if p.plan.maxBytes > 0 {
			if attemptNotify != nil {
				attemptNotify(Update{Stage: "Checking encoded size"})
			}
			info, err = os.Stat(output)
			if err != nil {
				return Result{}, err
			}
		}
		var result Result
		if p.plan.maxBytes == 0 || info.Size() <= p.plan.maxBytes {
			result, err = p.verifyOutput(attemptCtx, workspace, output, reference.OutputPath, attemptNotify)
			if err != nil {
				return Result{}, err
			}
			if err := p.checkSource(); err != nil {
				return Result{}, err
			}
			info, err = os.Stat(output)
			if err != nil {
				return Result{}, err
			}
		}
		if p.plan.maxBytes > 0 && info.Size() > p.plan.maxBytes {
			sizeError := fmt.Errorf("encoded output is %d bytes, above the %d-byte maximum", info.Size(), p.plan.maxBytes)
			if attempt == maxEncodingAttempts {
				return Result{}, fmt.Errorf("%w after %d encoding attempts; increase the limit, shorten the edit or change audio settings", sizeError, attempt)
			}
			videoBytes, err := videoPayloadBytes(ctx, p.tools.FFprobe, output)
			if err != nil {
				return Result{}, err
			}
			kbps, err := budget.retryVideoKbps(profile.VideoKbps, info.Size(), videoBytes)
			if err != nil {
				return Result{}, fmt.Errorf("%w; cannot retry: %w", sizeError, err)
			}
			if err := workspace.Close(); err != nil {
				return Result{}, err
			}
			profile.VideoKbps = kbps
			continue
		}
		path, err := publishExport(attemptCtx, target, output, sources)
		if path == "" {
			return Result{}, err
		}
		result.Path, result.Bytes, result.Attempts = path, info.Size(), attempt
		return result, err
	}
	return Result{}, errors.New("software export exhausted its encoding attempts")
}

func (p *ExportPlan) readReference(ctx context.Context, workspace *ffmpeg.Workspace, notify func(Update)) (ffmpeg.Result, error) {
	defer diagnostics.BeginExportStage(ctx, diagnostics.ExportReference).End()
	plan := p.plan
	stage := "Reading selected source timeline"
	if plan.maxBytes > 0 {
		plan.filterGraph += fmt.Sprintf(";%ssplit=2[vpass][vreference]", plan.outputMaps[0])
		plan.outputMaps = []string{"[vpass]"}
		stage = "Encoding " + p.profile.VideoEncoderLabel() + " (pass 1/2)"
	}
	arguments := plan.filterArguments(p.resources.Threads)
	if plan.maxBytes > 0 {
		arguments = append(arguments, p.profile.videoArguments(p.resources.Threads, 1, p.frameRateHint(), "video-stats")...)
		arguments = append(arguments, "-an", "-f", "null", "analysis.null", "-map", "[vreference]")
		for _, outputMap := range p.plan.outputMaps[1:] {
			arguments = append(arguments, "-map", outputMap)
		}
	}
	arguments = append(arguments, timelineArguments(p.profile.PixelFormat)...)
	return p.run(ctx, workspace, stage, ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: arguments, OutputName: "source-timeline.crc"}, notify)
}

func (p *ExportPlan) encodeAttempt(ctx context.Context, workspace *ffmpeg.Workspace, profile Profile, statsPath string, notify func(Update)) (ffmpeg.Result, error) {
	defer diagnostics.BeginExportStage(ctx, diagnostics.ExportEncode).End()
	pass := 0
	if p.plan.maxBytes > 0 {
		pass = 2
	}
	arguments := p.outputArguments(profile, pass, statsPath)
	stage := "Encoding " + profile.VideoEncoderLabel()
	if len(p.streams) > 1 {
		stage += " / " + profile.AudioName()
	}
	if pass > 0 {
		stage += " (pass 2/2)"
	}
	return p.run(ctx, workspace, stage, ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: arguments, OutputName: "encoded." + string(p.plan.Container())}, notify)
}

func (p *ExportPlan) verifyOutput(ctx context.Context, workspace *ffmpeg.Workspace, output, referencePath string, notify func(Update)) (Result, error) {
	defer diagnostics.BeginExportStage(ctx, diagnostics.ExportVerify).End()
	decodeArguments := []string{"-v", "error", "-xerror", "-err_detect", "explode", "-copyts", "-threads", fmt.Sprint(p.resources.Threads), "-protocol_whitelist", "file", "-i", output, "-map", "0:v", "-map", "0:a?"}
	decodeArguments = append(decodeArguments, timelineArguments(p.profile.PixelFormat)...)
	decoded, err := p.run(ctx, workspace, "Checking encoded timeline", ffmpeg.Request{Executable: p.tools.FFmpeg, Arguments: decodeArguments, OutputName: "encoded-timeline.crc"}, notify)
	if err != nil {
		return Result{}, fmt.Errorf("output decoding: %w", err)
	}
	metadata, err := probe.Read(ctx, p.tools.FFprobe, output)
	if err != nil {
		return Result{}, err
	}
	return p.verify(ctx, referencePath, decoded.OutputPath, metadata)
}

func publishExport(ctx context.Context, target exportfile.Target, output string, sources []string) (string, error) {
	defer diagnostics.BeginExportStage(ctx, diagnostics.ExportPublish).End()
	return target.Publish(ctx, output, sources...)
}

func (p *ExportPlan) outputArguments(profile Profile, pass int, statsPath string) []string {
	return append(p.plan.filterArguments(p.resources.Threads), p.outputOptions(profile, pass, statsPath, "")...)
}

func (p *ExportPlan) outputOptions(profile Profile, pass int, statsPath, bitstreamFilter string) []string {
	arguments := profile.videoArguments(p.resources.Threads, pass, p.frameRateHint(), statsPath)
	arguments = append(arguments, profile.audioArguments()...)
	for _, property := range [][2]string{{"-color_range", p.video.ColorRange}, {"-colorspace", p.video.ColorSpace}, {"-color_primaries", p.video.ColorPrimaries}, {"-color_trc", p.video.ColorTransfer}} {
		if property[1] != "" && property[1] != "unknown" {
			arguments = append(arguments, property[0], property[1])
		}
	}
	if profile.videoCodec() == "h264" && (p.video.ColorRange == "tv" || p.video.ColorRange == "pc") {
		fullRange := 0
		if p.video.ColorRange == "pc" {
			fullRange = 1
		}
		rangeFilter := fmt.Sprintf("h264_metadata=video_full_range_flag=%d", fullRange)
		if bitstreamFilter != "" {
			rangeFilter += "," + bitstreamFilter
		}
		bitstreamFilter = rangeFilter
	}
	if bitstreamFilter != "" {
		arguments = append(arguments, "-bsf:v", bitstreamFilter)
	}
	return p.muxArguments(arguments)
}

func (p *ExportPlan) muxArguments(arguments []string) []string {
	arguments = append(arguments, "-map_metadata", "-1", "-map_chapters", "-1", "-avoid_negative_ts", "disabled")
	for _, stream := range p.streams {
		if stream.Kind == "audio" {
			arguments = append(arguments, fmt.Sprintf("-ar:%d", stream.OutputIndex), fmt.Sprint(stream.SampleRate), fmt.Sprintf("-ac:%d", stream.OutputIndex), fmt.Sprint(stream.Channels))
		}
		if stream.Title != "" {
			arguments = append(arguments, fmt.Sprintf("-metadata:s:%d", stream.OutputIndex), "title="+stream.Title)
		}
		if stream.Language != "" {
			arguments = append(arguments, fmt.Sprintf("-metadata:s:%d", stream.OutputIndex), "language="+stream.Language)
		}
	}
	format := "mp4"
	if p.plan.Container() == domain.MKV {
		format = "matroska"
	} else {
		arguments = append(arguments, "-movie_timescale", fmt.Sprint(ffmpegTimeScale))
		if p.plan.mode != domain.Hybrid && p.profile.videoCodec() == "hevc" {
			arguments = append(arguments, "-tag:v", "hvc1")
		}
	}
	arguments = append(arguments, "-f", format)
	return arguments
}

func (p *ExportPlan) frameRateHint() *domain.Rational {
	if p.plan.cadence != nil {
		return &p.plan.cadence.FrameRate
	}
	if p.video.NominalFrameRate != nil {
		return p.video.NominalFrameRate
	}
	return p.video.AverageFrameRate
}

func (p *ExportPlan) run(ctx context.Context, workspace *ffmpeg.Workspace, stage string, request ffmpeg.Request, notify func(Update)) (ffmpeg.Result, error) {
	if notify == nil {
		return workspace.Run(ctx, request)
	}
	select {
	case <-workspace.Updates():
	default:
	}
	notify(Update{Stage: stage})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case value, ok := <-workspace.Updates():
				if !ok {
					return
				}
				update := Update{Stage: stage}
				if value.OutputTime != nil {
					update.OutputTime = *value.OutputTime
				}
				if value.Bytes != nil {
					update.Bytes = *value.Bytes
				}
				notify(update)
			case <-stop:
				return
			}
		}
	}()
	result, err := workspace.Run(ctx, request)
	close(stop)
	<-done
	return result, err
}
