package desktop

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// openTimesLimit caps open-times.log; older lines are dropped when it grows past this size.
const openTimesLimit = 64 << 10

var getTickCount64 = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount64")

// openTimes measures how long the first video opened by this process takes to reach the screen,
// stage by stage, and appends one line to open-times.log beside the preferences. It checks a few
// fields per frame until both the first video frame and the source metadata (ffprobe, which can
// finish after the frame) are in, and nothing afterwards; the file is written off the UI thread.
type openTimes struct {
	log                          string // open-times.log; empty disables the measurement
	window, open                 time.Time
	media                        string
	probeStart                   time.Time
	probed, ready, loaded, frame time.Time
	verify, library, initialize  time.Duration
	firstRead                    chan time.Duration // time to read the start of the video
	firstReadTime                time.Duration
	done                         bool
	written                      chan struct{}
}

func newOpenTimes(preferencesPath string) openTimes {
	if preferencesPath == "" {
		return openTimes{done: true}
	}
	return openTimes{log: filepath.Join(filepath.Dir(preferencesPath), "open-times.log")}
}

// noteOpen starts timing a video load; a newer load before the first frame replaces it.
func (o *openTimes) noteOpen(path string) {
	if o.done {
		return
	}
	*o = openTimes{log: o.log, window: o.window, open: time.Now(), media: path, firstRead: make(chan time.Duration, 1), firstReadTime: -1}
	// Reading the first 64 KiB of the video tells how quickly the disk answered at this moment.
	go func(path string, result chan<- time.Duration) {
		started := time.Now()
		file, err := os.Open(path)
		if err != nil {
			result <- -1
			return
		}
		defer file.Close()
		_, _ = file.Read(make([]byte, 64<<10))
		result <- time.Since(started)
	}(path, o.firstRead)
}

// noteProbeStart records when the held source probe was released.
func (o *openTimes) noteProbeStart() {
	if !o.done && !o.open.IsZero() && o.probeStart.IsZero() {
		o.probeStart = time.Now()
	}
}

// observe records the probe, player and load stages from the current frame's state.
func (v *Preview) observeOpenTimes() {
	o := &v.openTimes
	if o.done || o.open.IsZero() {
		return
	}
	now := time.Now()
	if o.probed.IsZero() {
		if s := v.Source(); s.Path == o.media && !s.Loading {
			o.probed = now
		}
	}
	if o.ready.IsZero() && v.state.Ready {
		o.ready = now
		o.verify, o.library, o.initialize = v.state.LibraryVerify, v.state.LibraryLoad, v.state.Initialize
	}
	if o.loaded.IsZero() && v.state.Loaded {
		o.loaded = now
	}
	o.finish()
}

// presentedOpenTimes records the first presented window frame and the first presented video
// frame, which completes the measurement.
func (v *Preview) presentedOpenTimes(videoFrame bool) {
	o := &v.openTimes
	if o.done {
		return
	}
	now := time.Now()
	if o.window.IsZero() {
		o.window = now
	}
	if videoFrame && o.frame.IsZero() && !o.open.IsZero() && !v.retiring {
		o.frame = now
		o.finish()
	}
}

// finish writes the line once the first frame and the metadata are both in.
func (o *openTimes) finish() {
	if o.done || o.frame.IsZero() || o.probed.IsZero() {
		return
	}
	o.done = true
	select {
	case o.firstReadTime = <-o.firstRead:
	default:
	}
	line := o.line(processStart(), systemUptime())
	o.written = make(chan struct{})
	go func(path string, line []byte, written chan struct{}) {
		defer close(written)
		appendOpenTimes(path, line)
	}(o.log, line, o.written)
}

// wait lets a pending log write finish before the app exits.
func (o *openTimes) wait() {
	if o.written != nil {
		select {
		case <-o.written:
		case <-time.After(2 * time.Second):
		}
	}
}

func (o *openTimes) line(process time.Time, uptime time.Duration) []byte {
	since := func(from, to time.Time) string {
		if from.IsZero() || to.IsZero() {
			return "-"
		}
		return to.Sub(from).Round(time.Millisecond).String()
	}
	duration := func(d time.Duration) string {
		if d < 0 {
			return "-"
		}
		return d.Round(time.Millisecond).String()
	}
	return fmt.Appendf(nil, "%s  uptime %s  process→window %s  open→mpv ready %s (dll hash %s, dll load %s, init %s)  open→loaded %s  open→first frame %s  open→ffprobe start %s  ffprobe %s  open→metadata %s  video first 64KiB %s  process→first frame %s  %s\n",
		o.frame.Format("2006-01-02 15:04:05"), uptime.Round(time.Second), since(process, o.window),
		since(o.open, o.ready), duration(o.verify), duration(o.library), duration(o.initialize),
		since(o.open, o.loaded), since(o.open, o.frame), since(o.open, o.probeStart), since(o.probeStart, o.probed), since(o.open, o.probed),
		duration(o.firstReadTime), since(process, o.frame), filepath.Base(o.media))
}

func appendOpenTimes(path string, line []byte) {
	data, _ := os.ReadFile(path)
	data = append(data, line...)
	if len(data) > openTimesLimit {
		data = data[len(data)-openTimesLimit/2:]
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	_ = os.WriteFile(path, data, 0o644)
}

func processStart() time.Time {
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return time.Time{}
	}
	var creation, exit, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(process, &creation, &exit, &kernel, &user) != nil {
		return time.Time{}
	}
	return time.Unix(0, creation.Nanoseconds())
}

func systemUptime() time.Duration {
	ms, _, _ := getTickCount64.Call()
	return time.Duration(ms) * time.Millisecond
}
