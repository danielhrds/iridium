package playback

/*
#cgo CPPFLAGS: -I${SRCDIR}/../../.cache/native/mpv/include
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -static-libgcc -static-libstdc++
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

//go:embed runtime.json
var runtimeJSON []byte

type nativeVideoState = C.video_state

type State struct {
	Ready, Loading, Loaded, Idle, Video, Paused bool
	Closing                                     bool
	Width, Height, Rotation                     int
	Aspect                                      float64
	Decoder, Error                              string
	Drops, DecoderDrops                         int64
	Position, Duration                          time.Duration
	RangeEnd                                    time.Duration
	HasPosition, HasDuration, Seekable, Seeking bool
	EOF, Moving                                 bool
	CompletedMove                               uint64
	ControlError                                string
	AudioError                                  string
	AudioEdit                                   uint64
	DefaultAudioStream                          int
	// LibraryVerify and LibraryLoad are how long hashing and mapping the shared libmpv DLL
	// took when it was loaded (LibraryOpen is the part of LibraryVerify spent opening the file);
	// Initialize is how long this player took from the loaded DLL to a ready client.
	LibraryOpen, LibraryVerify, LibraryLoad, Initialize time.Duration
}

type Options struct {
	MediaPath, LibraryPath string
	ShaderCacheDir         string // compiled D3D11 shaders; empty disables the cache
	Notify                 func()
	SharedLibrary          *Library
	AudioOnly              bool
	AudioStream            int
}

// DefaultShaderCacheDir returns the per-user directory for libmpv's compiled D3D11 shader cache.
func DefaultShaderCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "GoVideoEditor", "ShaderCache")
}

// Player owns one immutable media request. The render thread owns its renderer
// and must release it when Closing is published so Done can close.
type Player struct {
	options             Options
	context             context.Context
	cancel              context.CancelFunc
	state               atomic.Value
	clock               audioClockState
	audioClockRequested atomic.Bool
	audioPosition       audioPositionClock
	begin, resume, stop atomic.Bool
	done                chan struct{}
	clientMu            sync.Mutex
	client              *C.video_client
	clientUsers         sync.WaitGroup
	transport           transport
	audioEdit           atomic.Pointer[audioEditRequest]
	audioEditID         atomic.Uint64
	// volume is the listening volume in percent; volumePending asks the worker to apply it.
	volume        atomic.Int64
	volumePending atomic.Bool
	ownsLibrary   bool
}

func New(options Options) *Player {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Player{options: options, context: ctx, cancel: cancel, done: make(chan struct{})}
	if p.options.SharedLibrary == nil {
		p.options.SharedLibrary = NewLibrary(options.LibraryPath)
		p.ownsLibrary = true
	}
	p.state.Store(State{Loading: true, Idle: true, DefaultAudioStream: -1})
	p.audioClockRequested.Store(options.AudioOnly)
	go p.worker()
	return p
}
func (p *Player) Snapshot() State       { return p.state.Load().(State) }
func (p *Player) Done() <-chan struct{} { return p.done }
func (p *Player) Start()                { p.begin.Store(true); p.signal() }
func (p *Player) BeginPlayback()        { p.resume.Store(true); p.signal() }
func (p *Player) Stop()                 { p.transport.close(); p.stop.Store(true); p.signal() }
func (p *Player) Shutdown()             { p.transport.close(); p.cancel(); p.signal() }
func (p *Player) Paused() bool          { return p.transport.paused(p.Snapshot().Paused) }
func (p *Player) SetPaused(paused bool) {
	if p.Snapshot().Loaded && p.transport.setPaused(paused) {
		p.signal()
	}
}
func (p *Player) Seek(position time.Duration) uint64 {
	return p.seek(position, false)
}

func (p *Player) SeekApproximate(position time.Duration) uint64 {
	return p.seek(position, true)
}

func (p *Player) seek(position time.Duration, approximate bool) uint64 {
	s := p.Snapshot()
	if !s.Loaded || !s.Seekable || position < 0 {
		return 0
	}
	if s.HasDuration && position > s.Duration {
		position = s.Duration
	}
	id := p.transport.seekWithPrecision(position, approximate)
	if id != 0 {
		p.signal()
	}
	return id
}
func (p *Player) PlayRange(start, end time.Duration) uint64 {
	return p.prepareRange(start, end, false)
}

// PrepareRange seeks and keeps playback paused until ResumeRange.
func (p *Player) PrepareRange(start, end time.Duration) uint64 {
	return p.prepareRange(start, end, true)
}

func (p *Player) ResumeRange(id uint64) {
	if p.transport.resumeRange(id) {
		p.signal()
	}
}

func (p *Player) prepareRange(start, end time.Duration, hold bool) uint64 {
	s := p.Snapshot()
	if !s.Loaded || !s.Seekable || !s.HasDuration || start < 0 || end <= start || end > s.Duration {
		return 0
	}
	id := p.transport.prepareRange(start, end, hold)
	if id != 0 {
		p.signal()
	}
	return id
}
func (p *Player) RangeEnd() time.Duration { _, end := p.transport.requestedRange(); return end }
func (p *Player) Step(direction int) uint64 {
	s := p.Snapshot()
	fileEnd := s.EOF && (s.RangeEnd == 0 || !s.HasDuration || s.RangeEnd >= s.Duration)
	if !s.Loaded || !s.Video || !s.HasPosition || s.Seeking || (direction < 0 && (!s.Seekable || s.Position <= 0)) || (direction > 0 && fileEnd) {
		return 0
	}
	id := p.transport.step(direction)
	if id != 0 {
		p.signal()
	}
	return id
}
func (p *Player) Moving() bool { moving, _ := p.transport.status(); return moving }
func (p *Player) retainClient() *C.video_client {
	p.clientMu.Lock()
	client := p.client
	if client != nil {
		p.clientUsers.Add(1)
	}
	p.clientMu.Unlock()
	return client
}

func (p *Player) signal() {
	if client := p.retainClient(); client != nil {
		C.video_signal(client)
		p.clientUsers.Done()
	}
}
func (p *Player) publish(s State) {
	previous := p.state.Load().(State)
	if previous == s {
		return
	}
	p.state.Store(s)
	// Video frame callbacks already wake the UI for position-only updates.
	previous.Position = s.Position
	if previous != s && p.options.Notify != nil {
		p.options.Notify()
	}
}
func libraryPath(path string) (string, error) {
	if path == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		path = filepath.Join(filepath.Dir(exe), "libmpv-2.dll")
	}
	return filepath.Abs(path)
}
func verifyLibrary(ctx context.Context, path string) error {
	file, err := openLibraryFile(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return verifyLibraryFile(ctx, file)
}

// openLibraryFile opens the DLL for verification. It is timed on its own because the first open
// of a large executable can wait for the antivirus scan.
func openLibraryFile(path string) (*os.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open libmpv-2.dll at %q: %w; provide -mpv with its location", path, err)
	}
	return file, nil
}

// verifyLibraryFile hashes the DLL and compares it with the pinned build.
func verifyLibraryFile(ctx context.Context, file *os.File) error {
	var pin struct{ Version, SHA256 string }
	if err := json.Unmarshal(runtimeJSON, &pin); err != nil {
		return err
	}
	digest := sha256.New()
	buffer := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := file.Read(buffer)
		if n > 0 {
			_, _ = digest.Write(buffer[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != pin.SHA256 {
		return fmt.Errorf("libmpv DLL does not match the pinned %s build", pin.Version)
	}
	return nil
}

func clientError(client *C.video_client, code C.int) error {
	var message [256]C.char
	C.video_error(client, code, &message[0], C.int(len(message)))
	return errors.New(C.GoString(&message[0]))
}
func option(client *C.video_client, name, value string) error {
	n, v := C.CString(name), C.CString(value)
	defer C.free(unsafe.Pointer(n))
	defer C.free(unsafe.Pointer(v))
	if code := C.video_option(client, n, v); code < 0 {
		return fmt.Errorf("option %s: %w", name, clientError(client, code))
	}
	return nil
}
func command(client *C.video_client, args ...string) error {
	return requestCommand(client, 0, args...)
}
func requestCommand(client *C.video_client, request uint64, args ...string) error {
	var values [3]*C.char
	for i, arg := range args {
		values[i] = C.CString(arg)
		defer C.free(unsafe.Pointer(values[i]))
	}
	if code := C.video_command(client, C.uint64_t(request), values[0], values[1], values[2]); code < 0 {
		return clientError(client, code)
	}
	return nil
}
func (p *Player) worker() {
	defer func() {
		close(p.done)
		if p.options.Notify != nil {
			p.options.Notify()
		}
	}()
	s := State{Loading: true, Idle: true, DefaultAudioStream: -1}
	fail := func(err error) { s.Loading = false; s.Error = err.Error(); p.publish(s) }
	if p.ownsLibrary {
		defer func() {
			if err := p.options.SharedLibrary.Close(); err != nil {
				fail(err)
			}
		}()
	}
	path, err := p.options.SharedLibrary.acquire(p.context)
	if err != nil {
		fail(err)
		return
	}
	acquired := time.Now()
	s.LibraryOpen, s.LibraryVerify, s.LibraryLoad = p.options.SharedLibrary.loadTimes()
	defer func() {
		if err := p.options.SharedLibrary.release(); err != nil {
			fail(err)
		}
	}()
	name := C.CString(path)
	var message [256]C.char
	client := C.video_client_open(name, &message[0], C.int(len(message)))
	C.free(unsafe.Pointer(name))
	if client == nil {
		fail(errors.New(C.GoString(&message[0])))
		return
	}
	defer func() {
		// Stop accepting reservations. Closing tells the render thread to
		// release its renderer before the worker can destroy the client.
		p.clientMu.Lock()
		p.client = nil
		p.clientMu.Unlock()
		s.Closing = true
		p.publish(s)
		p.clientUsers.Wait()
		if C.video_client_close(client) != 0 {
			fail(errors.New("libmpv renderer remained active during player shutdown"))
		}
	}()
	p.clientMu.Lock()
	p.client = client
	p.clientMu.Unlock()
	options := [][2]string{{"config", "no"}, {"terminal", "no"}, {"vo", "libmpv"}, {"hwdec", "d3d11va"}, {"video-rotate", "no"}, {"keepaspect", "no"}, {"idle", "yes"}, {"keep-open", "yes"}, {"pause", "yes"}, {"osc", "no"}, {"input-default-bindings", "no"}, {"input-vo-keyboard", "no"}, {"load-scripts", "no"}, {"ytdl", "no"}, {"access-references", "no"}, {"audio-format", "float"}, {"demuxer-max-bytes", "64MiB"}, {"demuxer-max-back-bytes", "16MiB"}}
	if smokeSoftwareDecode(p.options.MediaPath) {
		options = append(options, [2]string{"hwdec", "no"})
	}
	var audioOnly C.int
	if p.options.AudioOnly {
		audioOnly = 1
		options = append(options, [2]string{"vid", "no"}, [2]string{"aid", "1"}, [2]string{"sid", "no"},
			[2]string{"audio-display", "no"}, [2]string{"demuxer-max-bytes", "4MiB"}, [2]string{"demuxer-max-back-bytes", "1MiB"})
	} else {
		// libmpv otherwise initializes unused interop backends when creating the renderer.
		options = append(options, [2]string{"gpu-hwdec-interop", "d3d11va"})
		if cacheDir := p.options.ShaderCacheDir; cacheDir != "" {
			if os.MkdirAll(cacheDir, 0o700) == nil {
				options = append(options, [2]string{"gpu-shader-cache", "yes"}, [2]string{"gpu-shader-cache-dir", cacheDir})
			}
		}
	}
	for _, pair := range options {
		if err := option(client, pair[0], pair[1]); err != nil {
			fail(err)
			return
		}
	}
	if code := C.video_initialize(client, audioOnly); code < 0 {
		fail(clientError(client, code))
		return
	}
	s.Ready = true
	s.Initialize = time.Since(acquired)
	p.publish(s)
	var native nativeVideoState
	started, stopping := false, false
	var controls transportWorker
	var audio audioWorker
	audioSelected := !p.options.AudioOnly
	audioInspected := false
	clockEnabled := false
	var previousAudioClock audioClockSample
	for p.context.Err() == nil {
		if wantClock := p.audioClockRequested.Load(); wantClock != clockEnabled {
			clockEnabled = wantClock
			var enabled C.int
			if clockEnabled {
				enabled = 1
			} else {
				p.audioPosition.store(0, 0)
				previousAudioClock = audioClockSample{}
			}
			// A missing audio clock leaves the preview on its timeline clock.
			C.video_observe_audio_clock(client, enabled)
		}
		if p.stop.Swap(false) {
			stopping = true
			p.begin.Store(false)
			s.Loaded = false
			s.RangeEnd = 0
			s.Loading = false
			p.publish(s)
			if err := command(client, "stop"); err != nil {
				fail(err)
			}
		}
		if p.begin.Swap(false) && !started && !stopping {
			started = true
			input, err := filepath.Abs(p.options.MediaPath)
			if err == nil {
				var info os.FileInfo
				info, err = os.Stat(input)
				if err == nil && !info.Mode().IsRegular() {
					err = errors.New("input must be a regular local video file")
				}
			}
			if err == nil {
				err = p.context.Err()
			}
			if err == nil {
				err = command(client, "loadfile", input, "replace")
			}
			if err != nil {
				fail(err)
			}
		}
		if p.resume.Swap(false) && started && !stopping {
			if err := command(client, "set", "pause", "no"); err != nil {
				fail(err)
			}
		}
		forwardStep := C.int(0)
		if controls.move.kind == moveForward {
			forwardStep = 1
		}
		polled := C.video_poll(client, &native, forwardStep)
		if polled > 0 {
			if clockEnabled && native.audio_updated != 0 {
				position, valid := secondsDuration(float64(native.audio_pts))
				var sample audioClockSample
				if valid && native.audio_received != 0 && native.paused == 0 && native.seeking == 0 {
					sample = audioClockSample{position, time.Since(audioClockEpoch) - time.Duration(native.audio_delivery_ns)}
				}
				// A seek can publish audio-pts while the device is still starting.
				// Use the clock only after it has advanced with monotonic time.
				if sample.follows(previousAudioClock) {
					p.audioPosition.store(sample.position, sample.observedAt)
				} else {
					p.audioPosition.store(0, 0)
				}
				previousAudioClock = sample
			}
			if previewAudioClocks {
				p.publishAudioClock(&native)
			}
		}
		if native.state_changed != 0 {
			s.Idle = native.idle != 0
			s.Video = native.video != 0
			s.Paused = native.paused != 0
			s.Width = int(native.width)
			s.Height = int(native.height)
			s.Rotation = int(native.rotation)
			s.Aspect = float64(native.aspect)
			s.Decoder = C.GoString(&native.decoder[0])
			s.Drops = int64(native.drops)
			s.DecoderDrops = int64(native.decoder_drops)
			s.Position, s.HasPosition = secondsDuration(float64(native.position))
			s.HasPosition = s.HasPosition && native.position_valid != 0
			s.Duration, s.HasDuration = secondsDuration(float64(native.duration))
			s.HasDuration = s.HasDuration && native.duration_valid != 0 && s.Duration > 0
			s.Seekable, s.Seeking, s.EOF = native.seekable != 0, native.seeking != 0, native.eof != 0
			// keep-open can clear eof-reached while holding the reported end position.
			s.EOF = s.EOF || (s.Paused && s.HasPosition && s.HasDuration && s.Position >= s.Duration)
			if native.loaded != 0 && !stopping {
				s.Loading = false
				s.Loaded = true
			}
			if native.error < 0 {
				s.Loading = false
				s.Loaded = false
				s.Error = clientError(client, native.error).Error()
			}
			if stopping && s.Idle && !s.Video {
				s.Width = 0
				s.Height = 0
				s.Decoder = ""
			}
		}
		// Drain earlier events before associating restart/position with a new command.
		if !stopping && s.Loaded && polled < C.VIDEO_EVENT_BATCH_LIMIT {
			if !s.Seeking && controls.move.id == 0 {
				if !audioInspected {
					audioInspected = true
					if err := audio.loadTracks(client); err != nil {
						fail(err)
					} else {
						for _, track := range audio.tracks {
							if track.selected {
								s.DefaultAudioStream = track.stream
								break
							}
						}
					}
				}
				if !audioSelected {
					audioSelected = true
					if err := audio.selectStream(client, p.options.AudioStream); err != nil {
						fail(err)
					}
				}
				if p.volumePending.Swap(false) {
					if err := audio.setListeningVolume(client, float64(p.volume.Load())); err != nil {
						s.AudioError = err.Error()
					}
				}
				if request := p.audioEdit.Swap(nil); request != nil {
					s.AudioError = ""
					changed, err := audio.apply(client, request.edit)
					if err != nil {
						s.AudioError = err.Error()
					}
					if changed && s.HasPosition && s.Seekable && !s.EOF {
						p.transport.restorePosition(s.Position)
					}
					s.AudioEdit = request.id
				}
			}
			controls.update(p, client, &native, &s)
		}
		s.Moving, s.CompletedMove = p.transport.status()
		p.publish(s)
		controlsReady := !stopping && s.Loaded && controls.ready(p, s)
		audioReady := !stopping && s.Loaded && !s.Seeking && controls.move.id == 0 && (p.audioEdit.Load() != nil || p.volumePending.Load())
		if p.context.Err() == nil && !p.begin.Load() && !p.resume.Load() && !p.stop.Load() && !controlsReady && !audioReady {
			if C.video_wait(client, ^C.uint(0)) != 0 {
				fail(errors.New("libmpv wake event failed"))
				return
			}
		}
	}
}

// Renderer is confined to the application's D3D11 render thread.
type Renderer struct {
	native *C.video_renderer
	client *C.video_client
	player *Player
}

func (p *Player) NewRenderer(device, window uintptr) (renderer *Renderer, err error) {
	if !p.Snapshot().Ready || p.context.Err() != nil {
		return nil, errors.New("libmpv player is not ready")
	}
	client := p.retainClient()
	if client == nil {
		return nil, errors.New("libmpv player has closed")
	}
	defer func() {
		if renderer == nil {
			p.clientUsers.Done()
		}
	}()
	afterRendererClientReserved()
	var message [256]C.char
	native := C.video_renderer_open(client, C.uintptr_t(device), C.uintptr_t(window), &message[0], C.int(len(message)))
	if native == nil {
		return nil, errors.New(C.GoString(&message[0]))
	}
	return &Renderer{native: native, client: client, player: p}, nil
}
func (r *Renderer) Render(target uintptr, force, skip bool) (bool, error) {
	var f, s, waitForTarget C.int
	if force {
		f = 1
	}
	if skip {
		s = 1
	} else if !r.player.Paused() {
		// Use the transport's pause intent because mpv briefly unpauses during a forward step.
		waitForTarget = 1
	}
	code := C.video_render(r.native, C.uintptr_t(target), f, s, waitForTarget)
	if code < 0 {
		return false, clientError(r.client, code)
	}
	return code > 0, nil
}
func (r *Renderer) ReportSwap() { C.video_swap(r.native) }
func (r *Renderer) Close() {
	if r != nil && r.native != nil {
		C.video_renderer_close(r.native)
		r.native, r.client = nil, nil
		r.player.clientUsers.Done()
		r.player = nil
	}
}

// SetVolume sets the listening volume in percent (0–100). It changes what the person hears, not
// the edit or the export.
func (p *Player) SetVolume(percent int) {
	p.volume.Store(int64(min(100, max(0, percent))))
	p.volumePending.Store(true)
	p.signal()
}

// OutputVolume reads mpv's current software volume in percent, for diagnostics and tests.
// mpv property reads are thread-safe; clientMu keeps the client alive during the call.
func (p *Player) OutputVolume() (float64, error) {
	p.clientMu.Lock()
	defer p.clientMu.Unlock()
	if p.client == nil {
		return 0, errors.New("libmpv player has closed")
	}
	var volume C.double
	if result := C.video_output_volume(p.client, &volume); result < 0 {
		return 0, clientError(p.client, result)
	}
	return float64(volume), nil
}
