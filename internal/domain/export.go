package domain

import (
	"errors"
	"fmt"
	"slices"
)

type ExportMode string

const (
	StreamCopy ExportMode = "stream_copy"
	Reencode   ExportMode = "reencode"
	Hybrid     ExportMode = "hybrid"
)

type Container string

const (
	MP4 Container = "mp4"
	MKV Container = "mkv"
)

type ExportSettings struct {
	Mode      ExportMode `json:"mode"`
	Container Container  `json:"container"`
	// A nil frame rate preserves source cadence, including VFR.
	FrameRate *Rational      `json:"frame_rate,omitempty"`
	MaxBytes  *int64         `json:"max_bytes,omitempty"`
	Audio     AudioOutput    `json:"audio,omitzero"`
	Video     VideoTransform `json:"video,omitzero"`
}

func (settings ExportSettings) Validate() error {
	if err := settings.Video.Validate(); err != nil {
		return err
	}
	if settings.Mode != Reencode && settings.Video.Active() {
		return errors.New("image edits require Precise / Re-encode")
	}
	if err := settings.Audio.Validate(); err != nil {
		return err
	}
	if settings.Mode == StreamCopy && settings.Audio.Mix {
		return errors.New("audio mixing requires Hybrid or Precise / Re-encode")
	}
	if settings.Mode != StreamCopy && settings.Mode != Reencode && settings.Mode != Hybrid {
		return fmt.Errorf("unknown export mode %q", settings.Mode)
	}

	if settings.Container != MP4 && settings.Container != MKV {
		return fmt.Errorf("unsupported output container %q", settings.Container)
	}

	if settings.FrameRate != nil {
		if err := settings.FrameRate.Validate(); err != nil {
			return fmt.Errorf("output frame rate: %w", err)
		}
	}

	if settings.MaxBytes != nil && *settings.MaxBytes <= 0 {
		return errors.New("maximum output size must be a positive byte count")
	}

	if settings.Mode == StreamCopy && (settings.FrameRate != nil || settings.MaxBytes != nil) {
		return errors.New("stream copy requires Source FPS and no maximum-size encoding request")
	}
	if settings.Mode == Hybrid && (settings.FrameRate != nil || settings.MaxBytes != nil) {
		return errors.New("hybrid export requires Source FPS and no maximum-size encoding request")
	}

	return nil
}

type ExportRequest struct {
	Project       Project        `json:"project"`
	VideoStream   int            `json:"video_stream"`
	AudioStreams  []int          `json:"audio_streams"`
	ExternalAudio []AudioSlice   `json:"external_audio,omitempty"`
	Settings      ExportSettings `json:"settings"`
}

func (request ExportRequest) Clone() ExportRequest {
	request.Project.Clips = slices.Clone(request.Project.Clips)
	for i := range request.Project.Clips {
		clip := &request.Project.Clips[i]
		clip.MutedAudio = slices.Clone(clip.MutedAudio)
		clip.AudioGains = slices.Clone(clip.AudioGains)
	}
	request.Project.Assets = slices.Clone(request.Project.Assets)
	for i := range request.Project.Assets {
		asset := &request.Project.Assets[i]
		asset.Streams = slices.Clone(asset.Streams)
		if asset.Duration != nil {
			duration := *asset.Duration
			asset.Duration = &duration
		}
	}
	request.AudioStreams = slices.Clone(request.AudioStreams)
	request.ExternalAudio = slices.Clone(request.ExternalAudio)
	if request.Settings.FrameRate != nil {
		fps := *request.Settings.FrameRate
		request.Settings.FrameRate = &fps
	}
	if request.Settings.MaxBytes != nil {
		limit := *request.Settings.MaxBytes
		request.Settings.MaxBytes = &limit
	}
	return request
}

func (request ExportRequest) AudioCount() int {
	count := len(request.AudioStreams)
	seen := make(map[uint64]bool)
	for _, audio := range request.ExternalAudio {
		if audio.Track == 0 || !seen[audio.Track] {
			count++
			seen[audio.Track] = true
		}
	}
	return count
}

func (request ExportRequest) VideoSourceID() string {
	if len(request.Project.Clips) != 0 {
		return request.Project.Clips[0].AssetID
	}
	if len(request.Project.Assets) == 1 {
		return request.Project.Assets[0].ID
	}
	return ""
}

func (request ExportRequest) Validate() error {
	if err := request.Project.Validate(); err != nil {
		return err
	}

	if len(request.Project.Clips) == 0 && (len(request.ExternalAudio) == 0 || len(request.AudioStreams) != 0) {
		return errors.New("export requires at least one kept clip")
	}

	if err := request.Settings.Validate(); err != nil {
		return err
	}
	if request.Settings.Audio.Mix && request.AudioCount() == 0 {
		return errors.New("select at least one audio track to mix")
	}
	if len(request.ExternalAudio) > MaxImportedAudioClips {
		return fmt.Errorf("export supports at most %d imported audio fragments", MaxImportedAudioClips)
	}
	for _, audio := range request.ExternalAudio {
		if err := audio.Validate(); err != nil {
			return err
		}
	}
	groups := GroupAudioSlices(request.ExternalAudio)
	if len(groups) > MaxImportedAudio {
		return fmt.Errorf("export supports at most %d imported audio tracks", MaxImportedAudio)
	}
	for _, group := range groups {
		for i, audio := range group {
			if audio.Path != group[0].Path || audio.Stream != group[0].Stream {
				return errors.New("audio fragments on a track must reference the same source")
			}
			if i > 0 && audio.Position < group[i-1].TimelineEnd() {
				return errors.New("audio fragments on the same output track cannot overlap")
			}
		}
	}
	if request.Settings.Mode == StreamCopy && len(request.ExternalAudio) != 0 {
		return errors.New("imported audio requires Hybrid or Precise / Re-encode")
	}

	sourceID := request.VideoSourceID()
	for _, clip := range request.Project.Clips {
		if clip.AssetID != sourceID {
			return errors.New("initial export supports clips from one source asset")
		}
	}

	var streams []Stream
	for _, asset := range request.Project.Assets {
		if asset.ID == sourceID {
			streams = asset.Streams
			break
		}
	}

	byIndex := make(map[int]Stream, len(streams))
	for _, stream := range streams {
		byIndex[stream.Index] = stream
	}

	video, exists := byIndex[request.VideoStream]
	if !exists || video.Kind != VideoStream || video.AttachedPicture {
		return errors.New("selected video stream is missing or is not playable video")
	}

	seen := make(map[int]bool, len(request.AudioStreams))
	for _, index := range request.AudioStreams {
		stream, exists := byIndex[index]
		if !exists || stream.Kind != AudioStream || seen[index] {
			return fmt.Errorf("audio stream %d is missing, duplicated or not audio", index)
		}

		seen[index] = true
	}
	if request.Settings.Mode == StreamCopy {
		for _, clip := range request.Project.Clips {
			for _, stream := range clip.MutedAudio {
				if seen[stream] {
					return errors.New("audio mutes require re-encoding")
				}
			}
			for _, gain := range clip.AudioGains {
				if seen[gain.Stream] {
					return errors.New("audio gain requires re-encoding")
				}
			}
		}
	}

	return nil
}
