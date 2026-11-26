//go:build !preview_baseline

package playback

const previewAudioClocks = false

type audioClockState struct{}

func (p *Player) publishAudioClock(*nativeVideoState) {}
