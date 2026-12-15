package playback

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"fmt"
	"strconv"
	"unsafe"
)

type audioEditRequest struct {
	id   uint64
	edit AudioEdit
}

func (p *Player) SetAudioEdit(edit AudioEdit) uint64 {
	id := p.audioEditID.Add(1)
	p.audioEdit.Store(&audioEditRequest{id: id, edit: edit})
	p.signal()
	return id
}

type audioWorker struct {
	tracks       []monitorTrack
	graph        string
	outputMuted  bool
	outputVolume float64
	outputGainDB float64
}

func (w *audioWorker) loadTracks(client *C.video_client) error {
	if w.tracks == nil {
		var native [64]C.video_audio_track
		count := int(C.video_audio_tracks(client, &native[0], C.int(len(native))))
		if count < 0 {
			return clientError(client, C.int(count))
		}
		w.tracks = make([]monitorTrack, 0, count)
		for _, track := range native[:count] {
			w.tracks = append(w.tracks, monitorTrack{stream: int(track.stream), id: int(track.id), selected: track.selected != 0})
		}
	}
	return nil
}

func (w *audioWorker) selectStream(client *C.video_client, stream int) error {
	if err := w.loadTracks(client); err != nil {
		return err
	}
	for _, track := range w.tracks {
		if track.stream == stream {
			if !track.selected {
				if err := setAudioProperty(client, "aid", strconv.Itoa(track.id)); err != nil {
					return err
				}
			}
			for i := range w.tracks {
				w.tracks[i].selected = w.tracks[i].stream == stream
			}
			return nil
		}
	}
	return fmt.Errorf("source audio stream #%d is unavailable", stream)
}

func (w *audioWorker) apply(client *C.video_client, edit AudioEdit) (bool, error) {
	if err := w.loadTracks(client); err != nil {
		return false, err
	}
	floatOutput := !edit.MonitorAll && C.video_float_audio_output(client) != 0
	route, err := edit.routing(w.tracks, w.graph != "", floatOutput)
	if err != nil {
		return false, err
	}
	graphChanged := route.graph != w.graph
	if graphChanged {
		if err := setAudioProperty(client, "lavfi-complex", route.graph); err != nil {
			return false, err
		}
		w.graph = route.graph
	}
	if route.muteOutput {
		if err := w.setOutputMuted(client, true); err != nil {
			return graphChanged, err
		}
	}
	if w.outputGainDB != route.outputGainDB {
		if err := setAudioProperty(client, "volume-gain", strconv.FormatFloat(route.outputGainDB, 'f', 9, 64)); err != nil {
			return graphChanged, err
		}
		w.outputGainDB = route.outputGainDB
	}
	if !route.muteOutput {
		return graphChanged, w.setOutputMuted(client, false)
	}
	return graphChanged, nil
}

func (w *audioWorker) setOutputMuted(client *C.video_client, muted bool) error {
	if w.outputMuted == muted {
		return nil
	}
	if muted {
		var current C.double
		if result := C.video_output_volume(client, &current); result < 0 {
			return clientError(client, result)
		}
		if err := setAudioProperty(client, "volume", "0"); err != nil {
			return err
		}
		w.outputVolume = float64(current)
	} else if err := setAudioProperty(client, "volume", strconv.FormatFloat(w.outputVolume, 'f', -1, 64)); err != nil {
		return err
	}
	w.outputMuted = muted
	return nil
}

func setAudioProperty(client *C.video_client, name, value string) error {
	key, text := C.CString(name), C.CString(value)
	defer C.free(unsafe.Pointer(key))
	defer C.free(unsafe.Pointer(text))
	if result := C.video_set_property(client, key, text); result < 0 {
		return clientError(client, result)
	}
	return nil
}

// setListeningVolume sets mpv's software volume. While the output is muted for an edit, the
// volume is kept and applied when the output is unmuted.
func (w *audioWorker) setListeningVolume(client *C.video_client, percent float64) error {
	if w.outputMuted {
		w.outputVolume = percent
		return nil
	}
	return setAudioProperty(client, "volume", strconv.FormatFloat(percent, 'f', -1, 64))
}
