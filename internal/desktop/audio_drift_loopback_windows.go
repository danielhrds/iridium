//go:build native_smoke && preview_baseline

package desktop

/*
#cgo LDFLAGS: -lmmdevapi
#include "audio_drift_loopback_windows.h"
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"video-editor/internal/playback"
)

const driftCaptureRate = 44100

type driftCaptureReport struct {
	Frames, Packets, FlaggedPackets uint64
	ClockOffsetNS                   int64
	ClockMappingUncertaintyNS       uint64
	SampleRate                      int
	Error                           string `json:",omitempty"`
}

func recordDriftLoopback(ctx context.Context, directory string, ready chan<- error) (report driftCaptureReport, err error) {
	defer func() {
		if ready != nil {
			ready <- err
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var code C.uint32_t
	capture := C.drift_loopback_open(&code)
	if capture == nil {
		return report, fmt.Errorf("activate process WASAPI loopback: HRESULT %#08x", uint32(code))
	}
	defer C.drift_loopback_close(capture)
	before := playback.BaselineNowNS()
	qpc := uint64(C.drift_qpc_100ns()) * 100
	after := playback.BaselineNowNS()
	report.ClockOffsetNS = int64(before+(after-before)/2) - int64(qpc)
	report.ClockMappingUncertaintyNS = (after - before) / 2
	report.SampleRate = driftCaptureRate

	wav, err := os.Create(filepath.Join(directory, "wasapi.wav"))
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, wav.Close()) }()
	if err = writeDriftWAVHeader(wav, 0); err != nil {
		return report, err
	}
	packets, err := os.Create(filepath.Join(directory, "wasapi-packets.csv"))
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, packets.Close()) }()
	metadata := bufio.NewWriter(packets)
	defer func() { err = errors.Join(err, metadata.Flush()) }()
	fmt.Fprintln(metadata, "wav_frame,device_frame,frames,qpc_100ns,flags")
	ready <- nil
	ready = nil
	buffer := make([]byte, 4*driftCaptureRate)
	var packet C.drift_packet
	for ctx.Err() == nil {
		result := C.drift_loopback_read(capture, unsafe.Pointer(&buffer[0]), driftCaptureRate, &packet, &code)
		if result < 0 {
			return report, fmt.Errorf("read WASAPI loopback: HRESULT %#08x", uint32(code))
		}
		if result == 0 {
			continue
		}
		if _, err := wav.Write(buffer[:4*int(packet.frames)]); err != nil {
			return report, err
		}
		if _, err := fmt.Fprintf(metadata, "%d,%d,%d,%d,%d\n", report.Frames, uint64(packet.position), uint32(packet.frames), uint64(packet.qpc_100ns), uint32(packet.flags)); err != nil {
			return report, err
		}
		report.Frames += uint64(packet.frames)
		report.Packets++
		if packet.flags&5 != 0 { // Device discontinuity or invalid packet timestamp.
			report.FlaggedPackets++
		}
	}
	if _, err = wav.Seek(0, io.SeekStart); err != nil {
		return report, err
	}
	return report, writeDriftWAVHeader(wav, uint32(4*report.Frames))
}

func writeDriftWAVHeader(w io.Writer, dataSize uint32) error {
	var header [44]byte
	copy(header[:], "RIFF")
	binary.LittleEndian.PutUint32(header[4:], dataSize+36)
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1)
	binary.LittleEndian.PutUint16(header[22:], 2)
	binary.LittleEndian.PutUint32(header[24:], driftCaptureRate)
	binary.LittleEndian.PutUint32(header[28:], 4*driftCaptureRate)
	binary.LittleEndian.PutUint16(header[32:], 4)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[40:], dataSize)
	_, err := w.Write(header[:])
	return err
}
