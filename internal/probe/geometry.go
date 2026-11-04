package probe

import (
	"errors"
	"math"

	"video-editor/internal/videogeometry"
)

func (v Video) Geometry() (videogeometry.Source, error) {
	source := videogeometry.Source{Width: v.Width, Height: v.Height, PixelAspect: 1}
	if v.Width <= 0 || v.Height <= 0 {
		return source, errors.New("video has invalid source dimensions")
	}
	if v.SampleAspectRatio != nil {
		if err := v.SampleAspectRatio.Validate(); err != nil {
			return source, err
		}
		source.PixelAspect = float64(v.SampleAspectRatio.Numerator) / float64(v.SampleAspectRatio.Denominator)
	}
	if v.RotationCCW != nil {
		r := *v.RotationCCW
		if math.IsNaN(r) || math.IsInf(r, 0) || math.Mod(r, 90) != 0 {
			return source, errors.New("image editing supports source rotation in 90-degree steps")
		}
		source.RotationCW = int(math.Mod(-r, 360))
	}
	return source, nil
}
