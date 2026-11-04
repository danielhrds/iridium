package reencode

import (
	"errors"
	"fmt"
	"strings"

	"video-editor/internal/domain"
	"video-editor/internal/videogeometry"
)

func (p *ExportPlan) prepareVideoTransform(settings domain.VideoTransform) error {
	if !settings.Active() && p.profile.Resolution.Source() {
		return nil
	}
	if err := settings.ValidateSource(p.video.Width, p.video.Height); err != nil {
		return err
	}
	source, err := p.video.Geometry()
	if err != nil {
		return err
	}
	var filters []string
	width, height := source.Width, source.Height
	if settings.ApplyCrop {
		c := settings.Crop
		width, height = c.Right-c.Left, c.Bottom-c.Top
		filters = append(filters, fmt.Sprintf("crop=w=%d:h=%d:x=%d:y=%d:exact=1", width, height, c.Left, c.Top))
	}
	o := settings.Geometry().Orientation(source.RotationCW)
	if o.QuarterTurns%2 != 0 {
		width, height = height, width
	}
	if p.profile.Resolution.Source() {
		if width%2 != 0 || height%2 != 0 {
			return errors.New("cropped 4:2:0 output needs even dimensions; adjust the crop or select an output resolution")
		}
		if p.profile.VideoEncoder == "libx265" && min(width, height) < 16 {
			return errors.New("HEVC requires cropped dimensions of at least 16 pixels; select an output resolution")
		}
	}
	switch o.QuarterTurns {
	case 0:
		if o.FlipH {
			filters = append(filters, "hflip")
		}
	case 1:
		direction := "clock"
		if o.FlipH {
			direction = "clock_flip"
		}
		filters = append(filters, "transpose="+direction)
	case 2:
		if o.FlipH {
			filters = append(filters, "vflip")
		} else {
			filters = append(filters, "hflip", "vflip")
		}
	case 3:
		direction := "cclock"
		if o.FlipH {
			direction = "cclock_flip"
		}
		filters = append(filters, "transpose="+direction)
	}
	if !p.profile.Resolution.Source() {
		frame, err := p.profile.FrameLayout(source, settings.Geometry())
		if err != nil {
			return err
		}
		content, size := frame.Content, frame.Size
		filters = append(filters, fmt.Sprintf("scale=w=%d:h=%d,setsar=1", content.Dx(), content.Dy()))
		if content.Dx() != size.X || content.Dy() != size.Y {
			if p.profile.ScaleMode == videogeometry.Fill {
				filters = append(filters, fmt.Sprintf("crop=w=%d:h=%d:x=%d:y=%d:exact=1", size.X, size.Y, -content.Min.X, -content.Min.Y))
			} else {
				filters = append(filters, fmt.Sprintf("pad=w=%d:h=%d:x=%d:y=%d", size.X, size.Y, content.Min.X, content.Min.Y))
			}
		}
	}
	if len(filters) == 0 {
		filters = append(filters, "null")
	}
	p.plan.videoFilters = strings.Join(filters, ",")
	return nil
}

func (plan Plan) videoInputOptions() []string {
	if plan.videoFilters == "" {
		return nil
	}
	return []string{"-noautorotate", "-display_rotation", "0"}
}
