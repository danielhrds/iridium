package domain

import "testing"

func TestVideoTransformValidation(t *testing.T) {
	valid := VideoTransform{Crop: VideoCrop{Left: 17, Top: 13, Right: 139, Bottom: 87}, ApplyCrop: true, QuarterTurns: 3, FlipH: true}
	if err := valid.ValidateSource(160, 96); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []ExportMode{StreamCopy, Hybrid, Reencode} {
		err := (ExportSettings{Mode: mode, Container: MP4, Video: valid}).Validate()
		if (err == nil) != (mode == Reencode) {
			t.Fatalf("mode %s accepted incompatible image edits: %v", mode, err)
		}
	}
	for _, invalid := range []VideoTransform{{QuarterTurns: -1}, {QuarterTurns: 4}, {ApplyCrop: true}, {Crop: VideoCrop{Left: 10, Top: 5, Right: 9, Bottom: 7}}, {Crop: VideoCrop{Right: 161, Bottom: 96}}} {
		if invalid.ValidateSource(160, 96) == nil {
			t.Fatalf("invalid transform accepted: %+v", invalid)
		}
	}
	valid.ApplyCrop, valid.QuarterTurns, valid.FlipH = false, 0, false
	if valid.Active() {
		t.Fatal("an unapplied crop draft changed the exported image")
	}
}
