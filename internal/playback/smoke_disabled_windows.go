//go:build !native_smoke

package playback

func afterRendererClientReserved() {}

func smokeSoftwareDecode(string) bool { return false }
