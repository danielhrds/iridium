package probe

import (
	"time"

	"video-editor/internal/domain"
)

type Rational = domain.Rational

type Metadata struct {
	Path      string
	Format    string
	Duration  *time.Duration
	StartTime *time.Duration
	Size      *int64
	BitRate   *int64
	Streams   []Stream
}

type Stream struct {
	Index          int
	Type           string
	Codec          string
	ExtradataHash  string
	TimeBase       *Rational
	StartPTS       *int64
	DurationTS     *int64
	InitialPadding int64
	StartTime      *time.Duration
	Duration       *time.Duration
	BitRate        *int64
	Default        bool
	Title          string
	Language       string
	Video          *Video
	Audio          *Audio
}

type Video struct {
	PixelFormat       string
	ColorTransfer     string
	ColorPrimaries    string
	ColorSpace        string
	ColorRange        string
	NALLengthSize     int
	Width             int
	Height            int
	SampleAspectRatio *Rational
	NominalFrameRate  *Rational
	AverageFrameRate  *Rational
	RotationCCW       *float64
	DisplayMatrix     string
	AttachedPicture   bool
}

type Audio struct {
	SampleRate    *int64
	Channels      int
	ChannelLayout string
}

func (a Audio) EffectiveLayout() string {
	if a.ChannelLayout != "" {
		return a.ChannelLayout
	}
	switch a.Channels {
	case 1:
		return "mono"
	case 2:
		return "stereo"
	default:
		return ""
	}
}
