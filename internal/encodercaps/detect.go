package encodercaps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

const (
	sampleWidth        = 640
	sampleHeight       = 360
	sampleFrames       = 8
	sampleRate         = 30
	sampleThreads      = 2
	encoderTimeout     = 10 * time.Second
	detectionTimeout   = 90 * time.Second
	diagnosticLimit    = 4096
	decodedSampleLimit = 16 << 10
)

type Encoder struct {
	Name, Codec, Backend string
	Hardware             bool
	SupportsSizeLimit    bool
}

type Support struct {
	Encoder
	Compiled, Available bool
	Reason              string
}

type Report struct {
	FFmpeg   mediatools.Binary
	Encoders []Support
}

var supportedEncoders = [...]Encoder{
	{Name: "libx264", Codec: "h264", Backend: "CPU", SupportsSizeLimit: true},
	{Name: "libx265", Codec: "hevc", Backend: "CPU", SupportsSizeLimit: true},
	{Name: "h264_nvenc", Codec: "h264", Backend: "NVIDIA NVENC", Hardware: true},
	{Name: "hevc_nvenc", Codec: "hevc", Backend: "NVIDIA NVENC", Hardware: true},
	{Name: "av1_nvenc", Codec: "av1", Backend: "NVIDIA NVENC", Hardware: true},
	{Name: "h264_amf", Codec: "h264", Backend: "AMD AMF", Hardware: true},
	{Name: "hevc_amf", Codec: "hevc", Backend: "AMD AMF", Hardware: true},
	{Name: "av1_amf", Codec: "av1", Backend: "AMD AMF", Hardware: true},
}

func Lookup(name string) (Encoder, bool) {
	for _, encoder := range supportedEncoders {
		if encoder.Name == name {
			return encoder, true
		}
	}
	return Encoder{}, false
}

func SizeLimitEncoder(codec string) (Encoder, bool) {
	for _, encoder := range supportedEncoders {
		if encoder.Codec == codec && encoder.SupportsSizeLimit {
			return encoder, true
		}
	}
	return Encoder{}, false
}

func Detect(parent context.Context, paths mediatools.Paths, update func(string)) (Report, error) {
	ctx, cancel := context.WithTimeout(parent, detectionTimeout)
	defer cancel()
	if update != nil {
		update("Inspecting FFmpeg...")
	}
	binary, err := mediatools.DiscoverFFmpeg(ctx, paths.FFmpeg)
	if err != nil {
		return Report{}, err
	}
	compiled, err := mediatools.Encoders(ctx, binary.Path)
	if err != nil {
		return Report{}, err
	}
	ffprobe, err := mediatools.DiscoverFFprobe(ctx, paths.FFprobe)
	if err != nil {
		return Report{}, err
	}
	tools := mediatools.Paths{FFmpeg: binary.Path, FFprobe: ffprobe.Path}
	encoders, err := checkEncoders(ctx, compiled, runtime.GOOS, update, func(ctx context.Context, encoder Encoder) error { return validateEncoder(ctx, tools, encoder) })
	if err != nil {
		return Report{}, err
	}
	return Report{FFmpeg: binary, Encoders: encoders}, nil
}

func checkEncoders(ctx context.Context, compiled []mediatools.Capability, platform string, update func(string), validate func(context.Context, Encoder) error) ([]Support, error) {
	results := make([]Support, 0, len(supportedEncoders))
	for _, encoder := range supportedEncoders {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		support := Support{Encoder: encoder, Compiled: slices.ContainsFunc(compiled, func(capability mediatools.Capability) bool {
			return capability.Name == encoder.Name && len(capability.Flags) > 0 && capability.Flags[0] == 'V'
		})}
		switch {
		case !support.Compiled:
			support.Reason = "Not included in this FFmpeg build."
		case encoder.Hardware && platform != "windows":
			support.Reason = "GPU encoder checks are supported on Windows."
		default:
			if update != nil {
				update("Testing " + encoder.Backend + " / " + encoder.Name + "...")
			}
			testContext, cancel := context.WithTimeout(ctx, encoderTimeout)
			err := validate(testContext, encoder)
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, ffmpeg.ErrCleanup) {
				return nil, err
			}
			if err == nil {
				support.Available = true
			} else {
				support.Reason = err.Error()
				if len(support.Reason) > diagnosticLimit {
					support.Reason = support.Reason[:diagnosticLimit] + " (truncated)"
				}
			}
		}
		results = append(results, support)
	}
	return results, nil
}

func validateEncoder(ctx context.Context, tools mediatools.Paths, encoder Encoder) (err error) {
	workspace, err := ffmpeg.NewWorkspace("")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, workspace.Close()) }()
	sample := fmt.Sprintf("testsrc2=size=%dx%d:rate=%d", sampleWidth, sampleHeight, sampleRate)
	format := "yuv420p"
	if encoder.Hardware {
		format = "nv12"
	}
	arguments := []string{
		"-v", "error", "-filter_threads", "1", "-f", "lavfi", "-i", sample,
		"-frames:v", strconv.Itoa(sampleFrames), "-an", "-c:v", encoder.Name, "-pix_fmt", format,
		"-threads", strconv.Itoa(sampleThreads), "-b:v", "1000000",
	}
	if encoder.Name == "libx265" {
		arguments = append(arguments, "-x265-params", fmt.Sprintf("pools=%d:frame-threads=1:log-level=error", sampleThreads))
	}
	arguments = append(arguments, "-f", "matroska")
	encoded, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, OutputName: "sample.mkv", Arguments: arguments})
	if err != nil {
		return err
	}
	metadata, err := probe.Read(ctx, tools.FFprobe, encoded.OutputPath)
	if err != nil {
		return err
	}
	if len(metadata.Streams) != 1 {
		return errors.New("encoder sample has an unexpected stream layout")
	}
	stream := metadata.Streams[0]
	if stream.Codec != encoder.Codec || stream.Video == nil {
		return fmt.Errorf("encoder sample has an unexpected codec: expected %s, got %s", encoder.Codec, stream.Codec)
	}
	decoded, err := workspace.Run(ctx, ffmpeg.Request{Executable: tools.FFmpeg, OutputName: "decoded.framehash", Arguments: []string{
		"-v", "error", "-xerror", "-err_detect", "explode", "-threads", strconv.Itoa(sampleThreads), "-protocol_whitelist", "file", "-i", encoded.OutputPath, "-map", "0:v:0", "-an", "-threads:v", strconv.Itoa(sampleThreads), "-fps_mode:v", "passthrough", "-f", "framehash",
	}})
	if err != nil {
		return err
	}
	if decoded.Progress.Frame == nil || *decoded.Progress.Frame != sampleFrames {
		return fmt.Errorf("encoder sample did not decode all %d frames", sampleFrames)
	}
	return validateDecodedSample(decoded.OutputPath)
}

func validateDecodedSample(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, decodedSampleLimit+1))
	if err != nil {
		return err
	}
	if len(data) > decodedSampleLimit {
		return errors.New("decoded sample report exceeded its size limit")
	}
	dimensions := fmt.Sprintf("%dx%d", sampleWidth, sampleHeight)
	found := false
	frames := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#dimensions ") {
			fields := strings.Fields(line)
			if found || len(fields) != 3 || fields[1] != "0:" || fields[2] != dimensions {
				return fmt.Errorf("decoded sample does not preserve the requested %s frame size: %s", dimensions, line)
			}
			found = true
		} else if line != "" && !strings.HasPrefix(line, "#") {
			frames++
		}
	}
	if !found || frames != sampleFrames {
		return fmt.Errorf("decoded sample must contain dimensions and %d frames", sampleFrames)
	}
	return nil
}
