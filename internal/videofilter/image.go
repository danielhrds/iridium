package videofilter

import (
	"errors"
	"fmt"
	"image"
	"strings"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
	"video-editor/internal/videogeometry"
)

type Output struct {
	Size image.Point
	Mode videogeometry.ScaleMode
}

type Plan struct {
	Filter string
	Size   image.Point
}

func Build(video probe.Video, settings domain.VideoTransform, output Output) (Plan, error) {
	if err := settings.ValidateSource(video.Width, video.Height); err != nil {
		return Plan{}, err
	}
	source, err := video.Geometry()
	if err != nil {
		return Plan{}, err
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
	if output.Size != (image.Point{}) {
		t := settings.Geometry()
		t.Mode = output.Mode
		frame, ok := videogeometry.LayoutFrame(source, t, output.Size, 2)
		if !ok {
			return Plan{}, errors.New("image cannot fit the output resolution with 4:2:0 pixel alignment")
		}
		content, size := frame.Content, frame.Size
		filters = append(filters, fmt.Sprintf("scale=w=%d:h=%d,setsar=1", content.Dx(), content.Dy()))
		if content.Dx() != size.X || content.Dy() != size.Y {
			if output.Mode == videogeometry.Fill {
				filters = append(filters, fmt.Sprintf("crop=w=%d:h=%d:x=%d:y=%d:exact=1", size.X, size.Y, -content.Min.X, -content.Min.Y))
			} else {
				filters = append(filters, fmt.Sprintf("pad=w=%d:h=%d:x=%d:y=%d", size.X, size.Y, content.Min.X, content.Min.Y))
			}
		}
		width, height = size.X, size.Y
	}
	if len(filters) == 0 {
		filters = append(filters, "null")
	}
	return Plan{Filter: strings.Join(filters, ","), Size: image.Pt(width, height)}, nil
}
