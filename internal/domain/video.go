package domain

import (
	"errors"

	"video-editor/internal/videogeometry"
)

type VideoCrop struct {
	Left, Top, Right, Bottom int
}

func (c VideoCrop) Bounds() videogeometry.Rect {
	return videogeometry.Rect{Left: float64(c.Left), Top: float64(c.Top), Right: float64(c.Right), Bottom: float64(c.Bottom)}
}

type VideoTransform struct {
	Crop         VideoCrop `json:"crop,omitzero"`
	ApplyCrop    bool      `json:"apply_crop,omitempty"`
	QuarterTurns int       `json:"quarter_turns,omitempty"`
	FlipH        bool      `json:"flip_h,omitempty"`
	FlipV        bool      `json:"flip_v,omitempty"`
}

func (v VideoTransform) Active() bool {
	return v.ApplyCrop || v.QuarterTurns != 0 || v.FlipH || v.FlipV
}

func (v VideoTransform) Validate() error {
	if v.QuarterTurns < 0 || v.QuarterTurns > 3 {
		return errors.New("video rotation must be between zero and three clockwise quarter turns")
	}
	if v.Crop == (VideoCrop{}) && !v.ApplyCrop {
		return nil
	}
	if v.Crop.Left < 0 || v.Crop.Top < 0 || v.Crop.Right <= v.Crop.Left || v.Crop.Bottom <= v.Crop.Top {
		return errors.New("video crop must select a nonempty source-pixel rectangle")
	}
	return nil
}

func (v VideoTransform) ValidateSource(width, height int) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if width <= 0 || height <= 0 || v.Crop.Right > width || v.Crop.Bottom > height {
		return errors.New("video crop exceeds the source dimensions")
	}
	return nil
}

func (v VideoTransform) Geometry() videogeometry.Transform {
	t := videogeometry.Transform{QuarterTurns: v.QuarterTurns, FlipH: v.FlipH, FlipV: v.FlipV}
	if v.ApplyCrop {
		t.Crop = v.Crop.Bounds()
	}
	return t
}
