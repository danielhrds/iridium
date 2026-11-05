package reencode

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"video-editor/internal/domain"
	"video-editor/internal/videogeometry"
)

func TestHardwareProfiles(t *testing.T) {
	for _, name := range []string{"h264_nvenc", "hevc_nvenc", "av1_nvenc", "h264_amf", "hevc_amf", "av1_amf"} {
		t.Run(name, func(t *testing.T) {
			p := BuiltinProfiles()[1]
			p.VideoEncoder, p.Speed, p.RateControl = name, "balanced", ConstantQP
			p.Quantizer = p.MaximumQuantizer()
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			args := p.videoArguments(2, 0, nil, "")
			if !slices.Contains(args, name) || !slices.Contains(args, "nv12") || slices.Contains(args, "-crf") {
				t.Fatalf("GPU arguments: %v", args)
			}
			p.Quantizer++
			if p.Validate() == nil {
				t.Fatal("out-of-range quantizer accepted")
			}
			p.RateControl = Quality
			if p.Validate() == nil {
				t.Fatal("GPU CRF accepted")
			}
			p.RateControl, p.VideoKbps = AverageBitrate, 6000
			for _, speed := range p.Speeds() {
				p.Speed = speed
				if err := p.Validate(); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(p.videoArguments(2, 0, nil, ""), "6000k") {
					t.Fatal("missing average bitrate")
				}
			}
			settings := domain.ExportSettings{Mode: domain.Reencode, Container: domain.MP4, MaxBytes: new(int64(20_000_000))}
			before := p
			if err := p.ValidateExport(settings, true); !errors.Is(err, ErrSizeLimitEncoder) || !strings.Contains(err.Error(), "CPU") {
				t.Fatalf("GPU size limit: %v", err)
			}
			if p != before {
				t.Fatal("size-limit validation changed the selected encoder")
			}
			name, ok := p.SizeLimitEncoder()
			if p.videoCodec() == "av1" {
				if ok {
					t.Fatal("AV1 silently changed codecs for the size limit")
				}
			} else {
				cpu := p
				cpu.VideoEncoder, cpu.Speed = name, "medium"
				if !ok || cpu.Hardware() || cpu.videoCodec() != p.videoCodec() {
					t.Fatal("CPU alternative changed codecs")
				}
				if err := cpu.ValidateExport(settings, true); err != nil {
					t.Fatal(err)
				}
			}
			settings.Mode, settings.MaxBytes = domain.Hybrid, nil
			if err := p.ValidateExport(settings, true); err != nil {
				t.Fatalf("inactive GPU blocked hybrid: %v", err)
			}
		})
	}
	p := BuiltinProfiles()[1]
	p.RateControl = ConstantQP
	if p.Validate() == nil {
		t.Fatal("CPU accepted GPU rate control")
	}
}

func TestSoftwareProfiles(t *testing.T) {
	profiles := BuiltinProfiles()
	for _, profile := range profiles {
		if err := profile.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	profiles[0].CRF = 51
	if BuiltinProfiles()[0].CRF == 51 {
		t.Fatal("builtin profiles are mutable shared state")
	}
	custom := BuiltinProfiles()[1]
	custom.Name = "Custom"
	custom.CRF = 20
	custom.Speed = "fast"
	custom.AudioKbps = 224
	if err := custom.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Profile){func(p *Profile) { p.CRF = -1 }, func(p *Profile) { p.CRF = 52 }, func(p *Profile) { p.VideoEncoder = "copy" }, func(p *Profile) { p.AudioEncoder = "copy" }, func(p *Profile) { p.PixelFormat = "yuv420p10le" }, func(p *Profile) { p.Speed = "invalid" }, func(p *Profile) { p.AudioKbps = 0 }} {
		profile := custom
		change(&profile)
		if err := profile.Validate(); err == nil {
			t.Fatal("invalid software profile accepted")
		}
	}
}

func TestEssentialProfileValidation(t *testing.T) {
	base := BuiltinProfiles()[1]
	for _, test := range []struct {
		name   string
		change func(*Profile)
	}{
		{"missing bitrate", func(p *Profile) { p.RateControl = AverageBitrate; p.VideoKbps = 0 }},
		{"unknown rate control", func(p *Profile) { p.RateControl = "invalid" }},
		{"odd dimensions", func(p *Profile) { p.Resolution = Resolution{Width: 1279, Height: 720} }},
		{"missing height", func(p *Profile) { p.Resolution = Resolution{Width: 1920} }},
		{"oversized output", func(p *Profile) { p.Resolution = Resolution{Width: 8194, Height: 720} }},
		{"unknown framing", func(p *Profile) { p.ScaleMode = videogeometry.Stretch + 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile := base
			test.change(&profile)
			if err := profile.Validate(); err == nil {
				t.Fatalf("invalid profile accepted: %+v", profile)
			}
		})
	}
	base.AudioEncoder = "pcm_s16le"
	base.AudioKbps = 0
	if err := base.ValidateContainer(domain.MP4, true); err == nil {
		t.Fatal("PCM was allowed in MP4")
	}
	if err := base.ValidateContainer(domain.MKV, true); err != nil {
		t.Fatal(err)
	}
	if err := base.ValidateContainer(domain.MP4, false); err != nil {
		t.Fatal("unused audio settings blocked a silent export")
	}
	base.VideoEncoder = "libx265"
	base.RateControl = AverageBitrate
	base.VideoKbps = 6000
	base.Resolution = Resolution{Width: 1280, Height: 720}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSizeLimitedProfileValidation(t *testing.T) {
	profile := BuiltinProfiles()[1]
	settings := domain.ExportSettings{Mode: domain.Reencode, Container: domain.MP4, MaxBytes: new(int64(20_000_000))}
	profile.CRF = -1
	if err := profile.ValidateExport(settings, true); err != nil {
		t.Fatalf("inactive CRF blocked automatic video budgeting: %v", err)
	}
	settings.MaxBytes = nil
	if err := profile.ValidateExport(settings, true); err == nil {
		t.Fatal("invalid active CRF was accepted")
	}
	settings.MaxBytes = new(int64(20_000_000))
	profile.RateControl, profile.VideoKbps = AverageBitrate, 0
	if err := profile.ValidateExport(settings, true); err != nil {
		t.Fatalf("inactive manual bitrate blocked automatic video budgeting: %v", err)
	}
	profile.AudioEncoder = "pcm_s16le"
	if err := profile.ValidateExport(settings, true); err == nil {
		t.Fatal("size mode bypassed container/audio compatibility")
	}
	settings.Container = domain.MKV
	profile.Resolution = Resolution{Width: 319, Height: 180}
	if err := profile.ValidateExport(settings, true); err == nil {
		t.Fatal("size mode bypassed resolution validation")
	}
}
