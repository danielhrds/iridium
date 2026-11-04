package domain

import "errors"

type AudioOutput struct {
	Mix        bool   `json:"mix,omitempty"`
	SampleRate int64  `json:"sample_rate,omitempty"`
	Layout     string `json:"layout,omitempty"`
	Average    bool   `json:"average,omitempty"`
}

func (a AudioOutput) Validate() error {
	if !a.Mix {
		if a != (AudioOutput{}) {
			return errors.New("audio format and averaging require a mixed output")
		}
		return nil
	}
	if a.SampleRate != 44100 && a.SampleRate != 48000 {
		return errors.New("mixed audio requires 44100 or 48000 Hz")
	}
	if a.Layout != "mono" && a.Layout != "stereo" {
		return errors.New("mixed audio requires mono or stereo output")
	}
	return nil
}

func (a AudioOutput) Channels() int {
	if a.Layout == "mono" {
		return 1
	}
	if a.Layout == "stereo" {
		return 2
	}
	return 0
}
