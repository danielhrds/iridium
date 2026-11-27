//go:build native_smoke && preview_baseline

package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/playback"
	"video-editor/internal/testmedia/require"
)

const driftSamplePeriod = 20 * time.Millisecond

type driftRun struct {
	Scenario, Media, Error string
	Started                time.Time
	StartNS, EndNS         uint64
	TrackIDs               []uint64
	Samples                []driftSample
	Actions                []driftAction
	Ranges                 []driftRange
	Capture                driftCaptureReport
}

type driftAction struct {
	AtNS   uint64
	Kind   string
	Target time.Duration
}

type driftControl struct {
	due, target time.Duration
	action      string
}

type driftRange struct {
	AtNS, Track, Move        uint64
	Timeline, Target, Actual time.Duration
	Correction               bool
}

type driftSample struct {
	AtNS, Sequence             uint64
	Source, Timeline           time.Duration
	Main                       playback.AudioClock
	MainPlaying, TimelineValid bool
	Tracks                     []driftTrackSample
}

type driftTrackSample struct {
	Track, Clip, Move            uint64
	Actual, Expected             time.Duration
	Clock                        playback.AudioClock
	Inside, Playing, HasPosition bool
}

func TestImportedAudioClockBaseline(t *testing.T) {
	runImportedAudioClock(t, false)
}

func TestImportedAudioClockAlignment(t *testing.T) {
	runImportedAudioClock(t, true)
}

func runImportedAudioClock(t *testing.T, verifyAlignment bool) {
	t.Helper()
	directory := os.Getenv("VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT")
	if directory == "" {
		t.Skip("set VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT for the WASAPI benchmark")
	}
	for _, name := range []string{"VIDEO_EDITOR_MPV_DLL", "VIDEO_EDITOR_FFPROBE_PATH"} {
		if os.Getenv(name) == "" {
			t.Fatalf("missing %s", name)
		}
	}
	scenario := os.Getenv("VIDEO_EDITOR_AUDIO_DRIFT_SCENARIO")
	mediaDirectory := os.Getenv("VIDEO_EDITOR_AUDIO_DRIFT_MEDIA")
	main := filepath.Join(mediaDirectory, "main.mkv")
	length := 15 * time.Second
	file, offset := "import-48000.wav", time.Duration(0)
	switch scenario {
	case "a":
		length = 5 * time.Minute
	case "b-positive":
		file, offset = "import-44100.wav", 2*time.Second
	case "b-negative":
		file, offset = "import-44100.wav", -2*time.Second
	case "c", "d", "e":
	case "f":
		main = os.Getenv("VIDEO_EDITOR_CUT_OBS")
		if main == "" {
			t.Skip("VIDEO_EDITOR_CUT_OBS was not provided")
		}
	default:
		t.Fatalf("unknown audio drift scenario %q", scenario)
	}
	if quick := os.Getenv("VIDEO_EDITOR_AUDIO_DRIFT_PILOT"); quick == "1" {
		length = 6 * time.Second
	}
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	report := driftRun{Scenario: scenario, Media: main, Started: time.Now().UTC(), Samples: make([]driftSample, 0, length/driftSamplePeriod+8)}
	defer func() {
		output, err := os.Create(filepath.Join(directory, "trace.json"))
		if err != nil {
			t.Error(err)
			return
		}
		defer output.Close()
		if err := json.NewEncoder(output).Encode(report); err != nil {
			t.Error(err)
		}
	}()
	require.AllowMissing(t)
	h := newPreviewHarness(t, main)
	v := h.v
	v.project.startPaused = true
	ctx, cancel := context.WithCancel(context.Background())
	captureReady := make(chan error, 1)
	captureDone := make(chan driftCaptureReport, 1)
	go func() {
		capture, err := recordDriftLoopback(ctx, directory, captureReady)
		if err != nil {
			capture.Error = err.Error()
		}
		captureDone <- capture
	}()
	defer func() { cancel(); report.Capture = <-captureDone }()
	if err := <-captureReady; err != nil {
		t.Logf("Process loopback could not start: %v", err)
	}
	h.waitFor(12*time.Second, func() bool {
		return v.controlsAvailable() && v.state.Paused && v.selection.rangeValue.ready() && v.state.HasDuration && v.state.Seekable
	})
	if scenario == "f" {
		length = min(length, v.state.Duration-time.Second)
		if length < 6*time.Second {
			t.Fatal("OBS source must provide at least seven seconds for the clock measurement")
		}
	}
	if scenario == "d" {
		for _, limits := range [][2]time.Duration{{8 * time.Second, 11800 * time.Millisecond}, {2 * time.Second, 5800 * time.Millisecond},
			{21 * time.Second, 24800 * time.Millisecond}, {13 * time.Second, 17 * time.Second}} {
			if err := v.segments.list.Add(limits[0], limits[1], v.state.Duration); err != nil {
				t.Fatal(err)
			}
		}
	}
	v.syncTimeline()
	addTrack := func(name string, shift time.Duration) {
		t.Helper()
		clip := domain.ImportedAudio{AudioReference: domain.AudioReference{
			Path: filepath.Join(mediaDirectory, name), Offset: shift, SourceEnd: min(v.timeline.index.Duration()-shift-time.Millisecond, 320*time.Second), SourceStream: 0,
		}, Stream: 0, Duration: 330 * time.Second}
		if _, err := os.Stat(clip.Path); err != nil {
			t.Fatal(err)
		}
		if _, err := v.segments.list.AddImportedAudio(clip); err != nil {
			t.Fatal(err)
		}
	}
	addTrack(file, offset)
	if scenario == "e" {
		addTrack("second-44100.wav", 1200*time.Millisecond)
	}
	v.syncTimeline()
	for _, track := range v.importedAudio.tracks {
		report.TrackIDs = append(report.TrackIDs, track.id)
	}
	traceImportedAudioRange = func(track uint64, timeline, target, actual time.Duration, move uint64, correction bool) {
		report.Ranges = append(report.Ranges, driftRange{playback.BaselineNowNS(), track, move, timeline, target, actual, correction})
	}
	defer func() { traceImportedAudioRange = nil }()

	var controls []driftControl
	if scenario == "c" {
		controls = []driftControl{
			{2400 * time.Millisecond, 0, "pause"}, {3150 * time.Millisecond, 0, "resume"},
			{5 * time.Second, 8 * time.Second, "seek"}, {7 * time.Second, 3500 * time.Millisecond, "seek"},
			{9 * time.Second, 11 * time.Second, "seek"}, {10 * time.Second, 0, "pause"},
			{10750 * time.Millisecond, 0, "resume"}, {13 * time.Second, 6400 * time.Millisecond, "seek"},
		}
	}
	start := time.Now()
	report.StartNS = playback.BaselineNowNS()
	report.Actions = append(report.Actions, driftAction{AtNS: report.StartNS, Kind: "play"})
	v.toggleEditorPlayback()
	sequence, nextSample := v.sequence.move, report.StartNS
	for time.Since(start) < length {
		if len(controls) != 0 && time.Since(start) >= controls[0].due {
			control := controls[0]
			controls = controls[1:]
			report.Actions = append(report.Actions, driftAction{playback.BaselineNowNS(), control.action, control.target})
			if control.action == "seek" {
				if v.Seek(control.target) == 0 {
					t.Fatalf("seek to %v rejected", control.target)
				}
			} else {
				v.toggleEditorPlayback()
			}
		}
		h.step()
		if v.failure != nil || v.state.ControlError != "" || v.importedAudio.previewError != "" {
			report.Error = fmt.Sprintf("preview %v, control %s, imported %s", v.failure, v.state.ControlError, v.importedAudio.previewError)
			t.Fatal(report.Error)
		}
		now := playback.BaselineNowNS()
		if v.sequence.move != 0 && v.sequence.move != sequence {
			sequence = v.sequence.move
			report.Actions = append(report.Actions, driftAction{now, "cut", v.cursorPosition()})
		}
		if now >= nextSample {
			report.Samples = append(report.Samples, readDriftSample(v))
			period := uint64(driftSamplePeriod)
			nextSample += ((now-nextSample)/period + 1) * period
		}
	}
	report.EndNS = playback.BaselineNowNS()
	verified := make(map[uint64]bool)
	for _, sample := range report.Samples {
		for _, track := range sample.Tracks {
			if track.Inside && track.Playing && track.Clock.WASAPI && track.Clock.AudioReceived != 0 && sample.Main.WASAPI && sample.Main.AudioReceived != 0 {
				verified[track.Track] = true
			}
		}
	}
	for _, track := range report.TrackIDs {
		if !verified[track] {
			t.Errorf("track %d did not have usable audio-pts from both WASAPI players", track)
		}
	}
	if verifyAlignment {
		verifyDriftTargets(t, &report)
	}
	t.Logf("%s: %d samples, %d range requests, %d measured WASAPI tracks", scenario, len(report.Samples), len(report.Ranges), len(verified))
}

func verifyDriftTargets(t *testing.T, report *driftRun) {
	t.Helper()
	const p95Limit, maxLimit = 20 * time.Millisecond, 40 * time.Millisecond
	const maxClockAge = uint64(100 * time.Millisecond)
	latest := make(map[[2]uint64]uint64)
	for _, move := range report.Ranges {
		if move.Move != 0 {
			latest[[2]uint64{move.Track, move.Move}] = move.AtNS
		}
		if move.Correction && move.Move != 0 {
			t.Errorf("track %d required a corrective seek at %v", move.Track, time.Duration(move.AtNS-report.StartNS))
		}
	}
	fresh := func(received, now, since uint64) bool {
		return received != 0 && received >= since && received <= now && now-received <= maxClockAge
	}
	byTrack := make(map[uint64][]time.Duration)
	action := 0
	for _, sample := range report.Samples {
		for action+1 < len(report.Actions) && report.Actions[action+1].AtNS <= sample.AtNS {
			action++
		}
		started := report.Actions[action].AtNS
		if !sample.MainPlaying || !sample.TimelineValid || !sample.Main.WASAPI || !fresh(sample.Main.AudioReceived, sample.AtNS, started) {
			continue
		}
		for _, track := range sample.Tracks {
			since := max(started, latest[[2]uint64{track.Track, track.Move}])
			if !track.Inside || !track.Playing || !track.HasPosition || !track.Clock.WASAPI || !fresh(track.Clock.AudioReceived, sample.AtNS, since) {
				continue
			}
			expected := track.Expected + sample.Main.AudioPTS - sample.Source
			delta := track.Clock.AudioPTS - expected + time.Duration(int64(sample.Main.AudioReceived)-int64(track.Clock.AudioReceived))
			byTrack[track.Track] = append(byTrack[track.Track], max(delta, -delta))
		}
	}
	for _, id := range report.TrackIDs {
		values := byTrack[id]
		if len(values) < 100 {
			t.Errorf("track %d has only %d comparable clock samples", id, len(values))
			continue
		}
		slices.Sort(values)
		index := (len(values) - 1) * 95
		lower, remainder := index/100, index%100
		p95 := values[lower] + (values[lower+1]-values[lower])*time.Duration(remainder)/100
		peak := values[len(values)-1]
		if p95 > p95Limit || peak > maxLimit {
			t.Errorf("track %d audio drift p95=%v (limit %v), maximum=%v (limit %v)", id, p95, p95Limit, peak, maxLimit)
		} else {
			t.Logf("track %d audio drift p95=%v, maximum=%v (%d samples)", id, p95, peak, len(values))
		}
	}
}

func readDriftSample(v *Preview) driftSample {
	position, valid := v.editorTimelinePosition()
	sample := driftSample{
		Sequence: v.sequence.move, Source: v.cursorPosition(), Timeline: position, TimelineValid: valid, Main: v.player.AudioClock(),
		MainPlaying: v.state.Loaded && !v.state.Paused && !v.state.Moving && !v.state.Seeking && !v.player.Moving(),
		Tracks:      make([]driftTrackSample, 0, len(v.importedAudio.tracks)),
	}
	for _, track := range v.importedAudio.tracks {
		row := driftTrackSample{Track: track.id, Move: track.move}
		for _, clip := range track.spans {
			if valid && position >= clip.Offset && position < clip.End() {
				row.Clip, row.Inside = clip.ID, true
				row.Expected = clip.SourceStart + position - clip.Offset
				break
			}
		}
		if track.player != nil {
			s := track.player.Snapshot()
			row.Clock, row.Actual, row.HasPosition = track.player.AudioClock(), s.Position, s.HasPosition
			row.Playing = s.Loaded && !s.Paused && !s.Seeking && !s.Moving && !s.EOF && !track.player.Moving()
		}
		sample.Tracks = append(sample.Tracks, row)
	}
	sample.AtNS = playback.BaselineNowNS()
	return sample
}
