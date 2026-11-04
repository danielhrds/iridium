package reencode

import (
	"errors"
	"image"

	"video-editor/internal/domain"
	"video-editor/internal/videofilter"
)

func (p *ExportPlan) prepareVideoTransform(settings domain.VideoTransform) error {
	if !settings.Active() && p.profile.Resolution.Source() {
		return nil
	}
	output := videofilter.Output{Size: image.Pt(p.profile.Resolution.Width, p.profile.Resolution.Height), Mode: p.profile.ScaleMode}
	plan, err := videofilter.Build(p.video, settings, output)
	if err != nil {
		return err
	}
	if p.profile.Resolution.Source() {
		if plan.Size.X%2 != 0 || plan.Size.Y%2 != 0 {
			return errors.New("cropped 4:2:0 output needs even dimensions; adjust the crop or select an output resolution")
		}
		if p.profile.VideoEncoder == "libx265" && min(plan.Size.X, plan.Size.Y) < 16 {
			return errors.New("HEVC requires cropped dimensions of at least 16 pixels; select an output resolution")
		}
	}
	p.plan.videoFilters = plan.Filter
	return nil
}

func (plan Plan) videoInputOptions() []string {
	if plan.videoFilters == "" {
		return nil
	}
	return []string{"-noautorotate", "-display_rotation", "0"}
}
