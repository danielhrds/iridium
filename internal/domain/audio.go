package domain

const (
	MinAudioGainDB = -60
	MaxAudioGainDB = 12
)

type AudioGain struct {
	Stream   int `json:"stream"`
	Decibels int `json:"db"`
}
