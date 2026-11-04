package domain

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

type StreamKind string

const (
	VideoStream      StreamKind = "video"
	AudioStream      StreamKind = "audio"
	SubtitleStream   StreamKind = "subtitle"
	DataStream       StreamKind = "data"
	AttachmentStream StreamKind = "attachment"
	UnknownStream    StreamKind = "unknown"
)

type Stream struct {
	Index           int        `json:"index"`
	Kind            StreamKind `json:"kind"`
	Codec           string     `json:"codec,omitempty"`
	Title           string     `json:"title,omitempty"`
	Language        string     `json:"language,omitempty"`
	AttachedPicture bool       `json:"attached_picture,omitempty"`
}

type Asset struct {
	ID       string     `json:"id"`
	Path     string     `json:"path"`
	Duration *Timestamp `json:"duration,omitempty"`
	Streams  []Stream   `json:"streams"`
}

func (asset Asset) Validate() error {
	if strings.TrimSpace(asset.ID) == "" || strings.TrimSpace(asset.Path) == "" || strings.ContainsRune(asset.Path, 0) {
		return errors.New("asset needs an ID and a valid media path")
	}

	if asset.Duration != nil {
		if err := asset.Duration.Validate(); err != nil {
			return fmt.Errorf("asset duration: %w", err)
		}

		if asset.Duration.Ticks <= 0 {
			return errors.New("known asset duration must be positive")
		}
	}

	if len(asset.Streams) == 0 {
		return errors.New("asset must identify its media streams")
	}

	seen := make(map[int]bool, len(asset.Streams))
	for _, stream := range asset.Streams {
		if stream.Index < 0 || seen[stream.Index] {
			return errors.New("asset stream indices must be non-negative and unique")
		}

		seen[stream.Index] = true

		switch stream.Kind {
		case VideoStream, AudioStream, SubtitleStream, DataStream, AttachmentStream, UnknownStream:
		default:
			return fmt.Errorf("unknown stream kind %q", stream.Kind)
		}

		if stream.AttachedPicture && stream.Kind != VideoStream {
			return errors.New("attached picture must be a video stream")
		}
	}

	return nil
}

type Clip struct {
	ID         string      `json:"id"`
	AssetID    string      `json:"asset_id"`
	Range      TimeRange   `json:"range"`
	MutedAudio []int       `json:"muted_audio,omitempty"`
	AudioGains []AudioGain `json:"audio_gains,omitempty"`
}

type Project struct {
	Assets []Asset `json:"assets"`
	Clips  []Clip  `json:"clips"`
}

func (project Project) Validate() error {
	_, err := project.Duration()
	return err
}

func (project Project) Duration() (Timestamp, error) {
	assets := make(map[string]Asset, len(project.Assets))
	for _, asset := range project.Assets {
		if err := asset.Validate(); err != nil {
			return Timestamp{}, fmt.Errorf("asset %q: %w", asset.ID, err)
		}

		if _, exists := assets[asset.ID]; exists {
			return Timestamp{}, fmt.Errorf("duplicate asset ID %q", asset.ID)
		}

		assets[asset.ID] = asset
	}

	type sourceInterval struct {
		start, end *big.Rat
		clipID     string
	}

	intervals := make(map[string][]sourceInterval)
	seen := make(map[string]bool, len(project.Clips))
	total := new(big.Rat)

	for _, clip := range project.Clips {
		if strings.TrimSpace(clip.ID) == "" || seen[clip.ID] {
			return Timestamp{}, errors.New("clip IDs must be non-empty and unique")
		}

		seen[clip.ID] = true
		asset, exists := assets[clip.AssetID]
		if !exists {
			return Timestamp{}, fmt.Errorf("clip %q references unknown asset %q", clip.ID, clip.AssetID)
		}

		if asset.Duration == nil {
			return Timestamp{}, fmt.Errorf("clip %q requires a known asset duration", clip.ID)
		}

		if err := clip.Range.Validate(*asset.Duration); err != nil {
			return Timestamp{}, fmt.Errorf("clip %q: %w", clip.ID, err)
		}
		for index, muted := range clip.MutedAudio {
			if slices.Contains(clip.MutedAudio[:index], muted) || !slices.ContainsFunc(asset.Streams, func(stream Stream) bool {
				return stream.Index == muted && stream.Kind == AudioStream
			}) {
				return Timestamp{}, fmt.Errorf("clip %q has invalid audio mute for stream %d", clip.ID, muted)
			}
		}
		for index, gain := range clip.AudioGains {
			if gain.Decibels == 0 || gain.Decibels < MinCombinedAudioGainDB || gain.Decibels > MaxCombinedAudioGainDB ||
				slices.ContainsFunc(clip.AudioGains[:index], func(prior AudioGain) bool { return prior.Stream == gain.Stream }) ||
				!slices.ContainsFunc(asset.Streams, func(stream Stream) bool {
					return stream.Index == gain.Stream && stream.Kind == AudioStream
				}) {
				return Timestamp{}, fmt.Errorf("clip %q has invalid audio gain for stream %d", clip.ID, gain.Stream)
			}
		}

		start, _ := clip.Range.Start.seconds()
		end, _ := clip.Range.End.seconds()
		intervals[asset.ID] = append(intervals[asset.ID], sourceInterval{start: start, end: end, clipID: clip.ID})
		total.Add(total, new(big.Rat).Sub(end, start))
	}

	for _, source := range intervals {
		slices.SortFunc(source, func(left, right sourceInterval) int {
			return left.start.Cmp(right.start)
		})

		for index := 1; index < len(source); index++ {
			if source[index-1].end.Cmp(source[index].start) > 0 {
				return Timestamp{}, fmt.Errorf("source ranges overlap in clips %q and %q", source[index-1].clipID, source[index].clipID)
			}
		}
	}

	return timestampFromSeconds(total)
}
