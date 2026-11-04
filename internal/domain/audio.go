package domain

const (
	MinAudioGainDB         = -60
	MaxAudioGainDB         = 12
	MinCombinedAudioGainDB = 2 * MinAudioGainDB
	MaxCombinedAudioGainDB = 2 * MaxAudioGainDB
)

type AudioGain struct {
	Stream   int `json:"stream"`
	Decibels int `json:"db"`
}
