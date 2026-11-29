package reencode

import (
	"errors"
	"fmt"
	"image"
	"slices"

	"video-editor/internal/domain"
	"video-editor/internal/encodercaps"
	"video-editor/internal/videogeometry"
)

type RateControl string

var ErrSizeLimitEncoder = errors.New("maximum file size requires a supported CPU encoder; select CPU / H.264 or CPU / HEVC")

const (
	Quality        RateControl = "quality"
	AverageBitrate RateControl = "average_bitrate"
	ConstantQP     RateControl = "constant_qp"

	minVideoKbps = 1
	maxVideoKbps = 1_000_000
)

type Resolution struct{ Width, Height int }

func (r Resolution) Source() bool { return r == (Resolution{}) }

func (r Resolution) Validate() error {
	if r.Source() {
		return nil
	}
	if r.Width < 2 || r.Height < 2 || r.Width > 8192 || r.Height > 8192 || r.Width%2 != 0 || r.Height%2 != 0 {
		return errors.New("output dimensions must be even values between 2 and 8192")
	}
	return nil
}

type Profile struct {
	Name         string
	VideoEncoder string
	PixelFormat  string
	CRF          int
	Quantizer    int `json:"Quantizer,omitempty"`
	Speed        string
	AudioEncoder string
	AudioKbps    int
	RateControl  RateControl
	VideoKbps    int
	Resolution   Resolution
	ScaleMode    videogeometry.ScaleMode
}

func (p Profile) FrameLayout(source videogeometry.Source, transform videogeometry.Transform) (videogeometry.FrameLayout, error) {
	if err := p.Resolution.Validate(); err != nil {
		return videogeometry.FrameLayout{}, err
	}
	transform.Mode = p.ScaleMode
	frame, ok := videogeometry.LayoutFrame(source, transform, image.Pt(p.Resolution.Width, p.Resolution.Height), 2)
	if !ok {
		return frame, errors.New("image cannot fit the output resolution with 4:2:0 pixel alignment; adjust the crop or output dimensions")
	}
	return frame, nil
}

func BuiltinProfiles() []Profile {
	return []Profile{
		{Name: "High quality", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 18, Speed: "medium", AudioEncoder: "aac", AudioKbps: 192},
		{Name: "Balanced", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 23, Speed: "medium", AudioEncoder: "aac", AudioKbps: 160},
		{Name: "More compression", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 28, Speed: "medium", AudioEncoder: "aac", AudioKbps: 128},
	}
}

func (p Profile) Validate() error {
	return p.validate(true)
}

func (p Profile) validate(checkRateControl bool) error {
	if p.Name == "" {
		return errors.New("export profile needs a name")
	}
	encoder, known := encodercaps.Lookup(p.VideoEncoder)
	if !known || p.PixelFormat != "yuv420p" {
		return errors.New("export profiles require a supported 8-bit 4:2:0 video encoder")
	}
	if checkRateControl {
		switch p.RateControl {
		case "", Quality:
			if encoder.Hardware {
				return errors.New("GPU encoding uses Constant QP or average bitrate")
			}
			if p.CRF < 0 || p.CRF > 51 {
				return errors.New("video CRF must be between 0 and 51")
			}
		case AverageBitrate:
			if p.VideoKbps < minVideoKbps || p.VideoKbps > maxVideoKbps {
				return fmt.Errorf("average video bitrate must be between %d and %d kbit/s", minVideoKbps, maxVideoKbps)
			}
		case ConstantQP:
			if !encoder.Hardware || p.Quantizer < 0 || p.Quantizer > p.MaximumQuantizer() {
				return fmt.Errorf("GPU quantizer must be between 0 and %d", p.MaximumQuantizer())
			}
		default:
			return errors.New("unsupported video rate-control mode")
		}
	}
	if !slices.Contains(p.Speeds(), p.Speed) {
		return errors.New("unsupported encoder speed preset")
	}
	if err := p.validateAudio(); err != nil {
		return err
	}
	if err := p.Resolution.Validate(); err != nil {
		return err
	}
	if p.ScaleMode > videogeometry.Stretch {
		return errors.New("unsupported output scaling mode")
	}
	if p.VideoEncoder == "libx265" && !p.Resolution.Source() && min(p.Resolution.Width, p.Resolution.Height) < 16 {
		return errors.New("HEVC requires output dimensions of at least 16 pixels")
	}
	return nil
}

func (p Profile) ValidateContainer(container domain.Container, audio bool) error {
	return p.ValidateExport(domain.ExportSettings{Mode: domain.Reencode, Container: container}, audio)
}

func (p Profile) ValidateExport(settings domain.ExportSettings, audio bool) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if settings.Mode != domain.Reencode && settings.Mode != domain.Hybrid {
		return errors.New("software profiles require Re-encode mode")
	}
	if settings.Mode == domain.Hybrid {
		if !p.Resolution.Source() {
			return errors.New("hybrid export requires Source resolution")
		}
		if err := p.validateAudio(); err != nil {
			return err
		}
	} else {
		if settings.MaxBytes != nil {
			encoder, _ := encodercaps.Lookup(p.VideoEncoder)
			if !encoder.SupportsSizeLimit {
				return ErrSizeLimitEncoder
			}
		}
		if err := p.validate(settings.MaxBytes == nil); err != nil {
			return err
		}
	}
	if audio && settings.Container == domain.MP4 && p.AudioEncoder == "pcm_s16le" {
		return errors.New("PCM 16-bit audio requires MKV; select AAC for MP4")
	}
	return nil
}

func (p Profile) validateAudio() error {
	if p.AudioEncoder != "aac" && p.AudioEncoder != "pcm_s16le" {
		return errors.New("audio encoding supports AAC or PCM 16-bit")
	}
	if p.AudioEncoder == "aac" && (p.AudioKbps < 8 || p.AudioKbps > 512) {
		return errors.New("AAC bitrate must be between 8 and 512 kbit/s per stream")
	}
	return nil
}

func (p Profile) videoCodec() string {
	encoder, _ := encodercaps.Lookup(p.VideoEncoder)
	return encoder.Codec
}

func (p Profile) VideoName() string {
	switch p.videoCodec() {
	case "h264":
		return "H.264"
	case "hevc":
		return "HEVC"
	case "av1":
		return "AV1"
	}
	return ""
}

func (p Profile) Hardware() bool {
	encoder, _ := encodercaps.Lookup(p.VideoEncoder)
	return encoder.Hardware
}

func (p Profile) SizeLimitEncoder() (string, bool) {
	encoder, ok := encodercaps.SizeLimitEncoder(p.videoCodec())
	return encoder.Name, ok
}
func (p Profile) Backend() string {
	encoder, _ := encodercaps.Lookup(p.VideoEncoder)
	return encoder.Backend
}

func (p Profile) VideoEncoderLabel() string {
	return p.Backend() + " / " + p.VideoName() + " (" + p.VideoEncoder + ")"
}

func (p Profile) MaximumQuantizer() int {
	if p.videoCodec() == "av1" {
		return 255
	}
	return 51
}
func (p Profile) Speeds() []string {
	if p.Hardware() {
		return []string{"speed", "balanced", "quality"}
	}
	return []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo"}
}

func (p Profile) AudioName() string {
	if p.AudioEncoder == "pcm_s16le" {
		return "PCM 16-bit"
	}
	return "AAC"
}

func (p Profile) videoArguments(threads, pass int, frameRate *domain.Rational, statsPath string) []string {
	if p.Hardware() {
		return p.hardwareArguments()
	}
	args := []string{"-enc_time_base:v", "filter", "-c:v", p.VideoEncoder, "-pix_fmt", p.PixelFormat, "-preset", p.Speed, "-threads:v", fmt.Sprint(threads)}
	if p.RateControl == AverageBitrate {
		args = append(args, "-b:v", fmt.Sprintf("%dk", p.VideoKbps))
	} else {
		args = append(args, "-crf", fmt.Sprint(p.CRF))
	}
	if p.VideoEncoder == "libx265" {
		parameters := fmt.Sprintf("pools=%d:frame-threads=1:log-level=error", threads)
		if pass > 0 {
			parameters += fmt.Sprintf(":pass=%d:stats=%s:fps=%d/%d", pass, statsPath, frameRate.Numerator, frameRate.Denominator)
		}
		args = append(args, "-x265-params", parameters)
	} else if pass > 0 {
		args = append(args, "-pass:v", fmt.Sprint(pass), "-passlogfile:v", statsPath, "-x264-params", fmt.Sprintf("fps=%d/%d", frameRate.Numerator, frameRate.Denominator))
	}
	return args
}

func (p Profile) audioArguments() []string {
	args := []string{"-c:a", p.AudioEncoder}
	if p.AudioEncoder == "aac" {
		args = append(args, "-profile:a", "aac_low", "-b:a", fmt.Sprintf("%dk", p.AudioKbps))
	}
	return args
}
