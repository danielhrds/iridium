package reencode

import "testing"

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
