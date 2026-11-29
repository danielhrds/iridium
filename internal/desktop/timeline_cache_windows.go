package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"crypto/sha256"

	"video-editor/internal/probe"
	"video-editor/internal/source"
	"video-editor/internal/videofilter"
)

const (
	timelineLocalLimit   = 250 << 20
	timelinePrivateH264  = 385 << 20
	timelinePrivateOther = 400 << 20
)

type timelineCacheSource struct {
	key               timelineMediaKey
	path, inputFilter string
	videoStream       int
	privateLimit      uint64
}

func inspectTimelineCacheSource(state source.State) timelineCacheSource {
	result := timelineCacheSource{path: state.Metadata.Path, videoStream: -1, privateLimit: timelinePrivateOther}
	if state.Identity == "" {
		// A source without a file identity can only reuse work within its current open.
		result.key.generation = state.Generation
	} else {
		result.key.identity = sha256.Sum256([]byte(state.Identity))
	}
	var stream *probe.Stream
	for i := range state.Metadata.Streams {
		candidate := &state.Metadata.Streams[i]
		if candidate.Index < 0 || candidate.Video == nil || candidate.Video.AttachedPicture {
			continue
		}
		if stream == nil || candidate.Default {
			stream = candidate
		}
		if candidate.Default {
			break
		}
	}
	if stream != nil {
		result.videoStream = stream.Index
		result.inputFilter = videofilter.RGBInputFilter(*stream.Video)
		if stream.Codec == "h264" {
			result.privateLimit = timelinePrivateH264
		}
	}
	return result
}

func timelineCacheUsage(includeGPU bool) (private, local uint64, ok bool) {
	var committed, resident C.uint64_t
	var gpu *C.uint64_t
	if includeGPU {
		gpu = &resident
	}
	ok = C.host_cache_usage(&committed, gpu) != 0
	return uint64(committed), uint64(resident), ok
}

func cacheRoom(usage, limit uint64) uint64 {
	return max(usage, limit) - usage
}
