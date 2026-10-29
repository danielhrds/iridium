package probe

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type rawFormat struct {
	Name      string `json:"format_name"`
	Duration  string `json:"duration"`
	StartTime string `json:"start_time"`
	Size      string `json:"size"`
	BitRate   string `json:"bit_rate"`
}

type rawStream struct {
	PixelFormat       string            `json:"pix_fmt"`
	ColorTransfer     string            `json:"color_transfer"`
	ColorPrimaries    string            `json:"color_primaries"`
	ColorSpace        string            `json:"color_space"`
	ColorRange        string            `json:"color_range"`
	Index             *int              `json:"index"`
	Type              string            `json:"codec_type"`
	Codec             string            `json:"codec_name"`
	ExtradataHash     string            `json:"extradata_hash"`
	TimeBase          string            `json:"time_base"`
	StartPTS          *int64            `json:"start_pts"`
	DurationTS        *int64            `json:"duration_ts"`
	StartTime         string            `json:"start_time"`
	Duration          string            `json:"duration"`
	BitRate           string            `json:"bit_rate"`
	Width             int               `json:"width"`
	Height            int               `json:"height"`
	NALLengthSize     string            `json:"nal_length_size"`
	SampleAspectRatio string            `json:"sample_aspect_ratio"`
	NominalFrameRate  string            `json:"r_frame_rate"`
	AverageFrameRate  string            `json:"avg_frame_rate"`
	SampleRate        string            `json:"sample_rate"`
	Channels          int               `json:"channels"`
	ChannelLayout     string            `json:"channel_layout"`
	InitialPadding    int64             `json:"initial_padding"`
	Tags              map[string]string `json:"tags"`
	Disposition       struct {
		Default         int `json:"default"`
		AttachedPicture int `json:"attached_pic"`
	} `json:"disposition"`
	SideData []struct {
		Type          string   `json:"side_data_type"`
		Rotation      *float64 `json:"rotation"`
		DisplayMatrix string   `json:"displaymatrix"`
	} `json:"side_data_list"`
}

func parse(data []byte) (Metadata, error) {
	var raw struct {
		Format  rawFormat   `json:"format"`
		Streams []rawStream `json:"streams"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Metadata{}, err
	}
	if raw.Format.Name == "" || len(raw.Streams) == 0 {
		return Metadata{}, errors.New("missing format or media streams")
	}
	var metadata Metadata
	metadata.Format = raw.Format.Name
	var err error
	metadata.Duration, metadata.StartTime, err = parseTimes(raw.Format.Duration, raw.Format.StartTime)
	if err != nil {
		return Metadata{}, fmt.Errorf("format: %w", err)
	}
	metadata.Size, err = parseInteger(raw.Format.Size)
	if err != nil {
		return Metadata{}, fmt.Errorf("format size: %w", err)
	}
	metadata.BitRate, err = parseInteger(raw.Format.BitRate)
	if err != nil {
		return Metadata{}, fmt.Errorf("format bitrate: %w", err)
	}
	seen := make(map[int]bool, len(raw.Streams))
	for _, item := range raw.Streams {
		if item.Index == nil || *item.Index < 0 || seen[*item.Index] || item.Type == "" {
			return Metadata{}, errors.New("missing, negative or duplicate stream index, or missing stream type")
		}
		seen[*item.Index] = true
		stream, err := normalizeStream(item)
		if err != nil {
			return Metadata{}, fmt.Errorf("stream %d: %w", *item.Index, err)
		}
		metadata.Streams = append(metadata.Streams, stream)
	}
	return metadata, nil
}

func normalizeStream(raw rawStream) (Stream, error) {
	stream := Stream{
		Index: *raw.Index, Type: raw.Type, Codec: raw.Codec,
		ExtradataHash: raw.ExtradataHash,
		StartPTS:      raw.StartPTS, DurationTS: raw.DurationTS,
		InitialPadding: raw.InitialPadding,
		Default:        raw.Disposition.Default != 0, Title: raw.Tags["title"], Language: raw.Tags["language"],
	}
	if raw.DurationTS != nil && *raw.DurationTS < 0 {
		return Stream{}, errors.New("negative duration_ts")
	}
	var err error
	stream.Duration, stream.StartTime, err = parseTimes(raw.Duration, raw.StartTime)
	if err != nil {
		return Stream{}, err
	}
	stream.TimeBase, err = parseRational(raw.TimeBase, "/")
	if err != nil {
		return Stream{}, fmt.Errorf("time base: %w", err)
	}
	stream.BitRate, err = parseInteger(raw.BitRate)
	if err != nil {
		return Stream{}, fmt.Errorf("bitrate: %w", err)
	}
	switch raw.Type {
	case "video":
		video := &Video{
			Width: raw.Width, Height: raw.Height, AttachedPicture: raw.Disposition.AttachedPicture != 0,
			PixelFormat: raw.PixelFormat, ColorRange: raw.ColorRange, ColorSpace: raw.ColorSpace,
			ColorTransfer: raw.ColorTransfer, ColorPrimaries: raw.ColorPrimaries,
		}
		if raw.NALLengthSize != "" {
			size, err := parseInteger(raw.NALLengthSize)
			if err != nil || size == nil || *size < 1 || *size > 4 {
				return Stream{}, errors.New("invalid NAL length size")
			}
			video.NALLengthSize = int(*size)
		}
		if video.Width < 0 || video.Height < 0 {
			return Stream{}, errors.New("negative video dimensions")
		}
		for _, field := range []struct {
			name, value, separator string
			target                 **Rational
		}{
			{"sample aspect ratio", raw.SampleAspectRatio, ":", &video.SampleAspectRatio},
			{"nominal frame rate", raw.NominalFrameRate, "/", &video.NominalFrameRate},
			{"average frame rate", raw.AverageFrameRate, "/", &video.AverageFrameRate},
		} {
			*field.target, err = parseRational(field.value, field.separator)
			if err != nil {
				return Stream{}, fmt.Errorf("%s: %w", field.name, err)
			}
		}
		video.RotationCCW, video.DisplayMatrix, err = parseRotation(raw)
		if err != nil {
			return Stream{}, err
		}
		stream.Video = video
	case "audio":
		if raw.Channels < 0 || raw.InitialPadding < 0 {
			return Stream{}, errors.New("negative channel count or initial padding")
		}
		sampleRate, err := parseInteger(raw.SampleRate)
		if err != nil {
			return Stream{}, fmt.Errorf("sample rate: %w", err)
		}
		stream.Audio = &Audio{SampleRate: sampleRate, Channels: raw.Channels, ChannelLayout: raw.ChannelLayout}
	}
	return stream, nil
}

func parseInteger(value string) (*int64, error) {
	if value == "" || value == "N/A" {
		return nil, nil
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number < 0 {
		return nil, fmt.Errorf("invalid non-negative integer %q", value)
	}
	return &number, nil
}

func parseTimes(duration, start string) (*time.Duration, *time.Duration, error) {
	var values [2]*time.Duration
	for index, value := range []string{duration, start} {
		if value == "" || value == "N/A" {
			continue
		}
		_, numberErr := strconv.ParseFloat(value, 64)
		parsed, err := time.ParseDuration(value + "s")
		if numberErr != nil || err != nil || (index == 0 && parsed < 0) {
			return nil, nil, fmt.Errorf("invalid duration/start time %q", value)
		}
		values[index] = &parsed
	}
	return values[0], values[1], nil
}

func parseRational(value, separator string) (*Rational, error) {
	if value == "" || value == "N/A" {
		return nil, nil
	}
	numerator, denominator, ok := strings.Cut(value, separator)
	n, nErr := strconv.ParseInt(numerator, 10, 64)
	d, dErr := strconv.ParseInt(denominator, 10, 64)
	if !ok || nErr != nil || dErr != nil || n < 0 || d < 0 || (d == 0 && n != 0) {
		return nil, fmt.Errorf("invalid positive rational %q", value)
	}
	if n == 0 {
		return nil, nil
	}
	a, b := n, d
	for b != 0 {
		a, b = b, a%b
	}
	return &Rational{Numerator: n / a, Denominator: d / a}, nil
}

func parseRotation(raw rawStream) (*float64, string, error) {
	for _, side := range raw.SideData {
		if side.Type == "Display Matrix" {
			return side.Rotation, side.DisplayMatrix, nil
		}
	}
	value := raw.Tags["rotate"]
	if value == "" || value == "N/A" {
		return nil, "", nil
	}
	angle, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(angle) || math.IsInf(angle, 0) {
		return nil, "", fmt.Errorf("invalid rotation %q", value)
	}
	// Legacy rotate tags have the opposite sign to display-matrix rotation.
	angle = math.Mod(-angle, 360)
	if angle > 180 {
		angle -= 360
	} else if angle < -180 {
		angle += 360
	}
	return &angle, "", nil
}
