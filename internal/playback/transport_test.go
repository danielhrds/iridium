package playback

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestRestorePositionPreservesRangeAndYieldsToUserSeek(t *testing.T) {
	var control transport
	id := control.prepareRange(time.Second, 3*time.Second, false)
	_, active := control.take(true, true)
	control.finishMove(active.id)
	control.restorePosition(2 * time.Second)
	if rangeID, end := control.requestedRange(); rangeID != id || end != 3*time.Second {
		t.Fatalf("position restore changed the playback range: %d / %s", rangeID, end)
	}
	_, restore := control.take(true, true)
	if !restore.keepRange || restore.position != 2*time.Second {
		t.Fatalf("position restore was not queued: %+v", restore)
	}
	control.finishMove(restore.id)
	seek := control.seek(4 * time.Second)
	control.restorePosition(2 * time.Second)
	_, move := control.take(true, true)
	if move.id != seek || move.keepRange || move.position != 4*time.Second {
		t.Fatalf("position restore replaced the user's seek: %+v", move)
	}
}

func TestTransportRetainsLatestSeek(t *testing.T) {
	var control transport
	first := control.seek(time.Second)
	_, active := control.take(true, true)
	if active.id != first {
		t.Fatal("first seek not delivered")
	}
	var last uint64
	for i := 0; i < 10000; i++ {
		last = control.seek(time.Duration(i) * time.Millisecond)
	}
	if control.step(1) != 0 {
		t.Fatal("step accepted while seeking")
	}
	if control.ready(true, false) {
		t.Fatal("pending seek bypassed the in-flight limit")
	}
	control.finishMove(first)
	if moving, _ := control.status(); !moving {
		t.Fatal("pending target was lost")
	}
	_, pending := control.take(true, true)
	if pending.id != last || pending.position != 9999*time.Millisecond {
		t.Fatalf("wrong latest seek: %+v", pending)
	}
	control.finishMove(last)
	if moving, completed := control.status(); moving || completed != last {
		t.Fatal("move did not finish")
	}
}

func TestPauseAcknowledgementCannotOverwriteNewerRequest(t *testing.T) {
	var control transport
	control.setPaused(true)
	first, _ := control.take(true, false)
	control.setPaused(false)
	control.finishPause(first.id)
	if control.paused(true) {
		t.Fatal("stale acknowledgement overwrote resume")
	}
	last, _ := control.take(true, false)
	control.finishPause(last.id)
	if !control.paused(true) {
		t.Fatal("confirmed request did not return to actual state")
	}
}

func TestFrameStepKeepsPausedIntentUntilExplicitResume(t *testing.T) {
	for _, direction := range []int{-1, 1} {
		var control transport
		id := control.step(direction)
		pause, _ := control.take(true, true)
		control.finishPause(pause.id)
		if !control.paused(false) {
			t.Fatal("mpv's transient unpause replaced the frame-step pause intent")
		}
		control.finishMove(id)
		if !control.paused(false) {
			t.Fatal("a delayed native pause notification changed the intended mode")
		}
		control.seek(time.Second)
		if !control.paused(false) {
			t.Fatal("seeking after a frame step unexpectedly resumed playback")
		}
		control.setPaused(false)
		if control.paused(true) {
			t.Fatal("explicit Play did not override frame-step pause intent")
		}
		resume, _ := control.take(true, false)
		control.finishPause(resume.id)
		if control.paused(false) {
			t.Fatal("completed resume retained frame-step pause intent")
		}
	}
}

func TestSelectionPlaybackClearsFrameStepPauseIntent(t *testing.T) {
	var control transport
	id := control.step(1)
	pause, _ := control.take(true, true)
	control.finishPause(pause.id)
	control.finishMove(id)
	id = control.prepareRange(time.Second, 2*time.Second, false)
	control.take(true, true)
	control.resumeRange(id)
	if control.paused(true) {
		t.Fatal("Play selection was still treated as paused after a frame step")
	}
	control.close()
	if control.paused(false) {
		t.Fatal("closed transport retained frame-step pause intent")
	}
}

func TestStepsAreBoundedAndStopRejectsCommands(t *testing.T) {
	var control transport
	id := control.step(-1)
	pause, move := control.take(true, true)
	if id == 0 || move.id != id || move.kind != moveBackward || !pause.paused {
		t.Fatal("step did not request pause and backward motion")
	}
	if control.step(1) != 0 {
		t.Fatal("second step accepted while busy")
	}
	control.finishMove(id)
	if control.step(1) == 0 {
		t.Fatal("step refused after completion")
	}
	control.close()
	if control.setPaused(false) || control.seek(time.Second) != 0 || control.step(1) != 0 || control.ready(true, true) {
		t.Fatal("commands accepted after stop")
	}
}

func TestConcurrentTransportRequests(t *testing.T) {
	var control transport
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Go(func() {
			for n := 0; n < 1000; n++ {
				control.setPaused(n%2 == 0)
				control.seek(time.Duration(n) * time.Millisecond)
				if n%4 == 0 {
					control.prepareRange(0, 2*time.Second, false)
				}
				control.paused(false)
			}
		})
	}
	workers.Wait()
	last := control.seek(3 * time.Second)
	_, move := control.take(true, true)
	if move.id != last || move.position != 3*time.Second {
		t.Fatal("concurrent requests lost the final target")
	}
}

func TestScrubbingPreservesFinalExactSeek(t *testing.T) {
	var control transport
	first := control.seek(time.Second)
	_, active := control.take(false, true)
	if active.kind != moveSeek || active.id != first {
		t.Fatal("exact preview request was not delivered")
	}
	for n := 0; n < 10000; n++ {
		control.seek(time.Duration(n) * time.Millisecond)
	}
	final := control.seek(4250 * time.Millisecond)
	if control.ready(false, false) {
		t.Fatal("scrubbing bypassed the in-flight command limit")
	}
	control.finishMove(first)
	_, pending := control.take(false, true)
	if pending.id != final || pending.kind != moveSeek || pending.position != 4250*time.Millisecond {
		t.Fatalf("final exact target was lost: %+v", pending)
	}
	control.finishMove(final)
	if moving, completed := control.status(); moving || completed != final {
		t.Fatal("final exact seek did not finish")
	}
}

func TestPlaybackSecondsValidation(t *testing.T) {
	for _, input := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 1e100} {
		if _, ok := secondsDuration(input); ok {
			t.Fatalf("accepted invalid seconds %g", input)
		}
	}
	if value, ok := secondsDuration(1.23456789); !ok || value != 1234567890*time.Nanosecond {
		t.Fatalf("lost fractional timing: %s, %t", value, ok)
	}
}

func TestRangePlaybackIsBoundedAndManualCommandsCancelResume(t *testing.T) {
	var control transport
	id := control.prepareRange(time.Second, 2*time.Second, false)
	pause, move := control.take(true, true)
	if id == 0 || !pause.paused || !pause.keepRange || move.kind != moveRange || move.end != 2*time.Second {
		t.Fatal("range playback did not queue pause and bounded seek")
	}
	control.resumeRange(id)
	resume, _ := control.take(true, false)
	if resume.paused || !resume.keepRange || resume.id == 0 {
		t.Fatal("range seek did not queue bounded playback")
	}
	control.finishMove(id)
	id = control.prepareRange(time.Second, 3*time.Second, false)
	control.take(true, true)
	control.setPaused(true)
	control.resumeRange(id)
	pause, _ = control.take(true, false)
	if !pause.paused || pause.keepRange {
		t.Fatal("stale range completion overwrote manual pause")
	}
	if _, end := control.requestedRange(); end != 0 {
		t.Fatal("manual pause retained range mode")
	}
	control.finishMove(id)
	id = control.prepareRange(0, time.Second, false)
	control.take(true, true)
	latest := control.seek(4 * time.Second)
	control.resumeRange(id)
	if control.ready(true, false) {
		t.Fatal("old range resumed after a newer seek")
	}
	control.finishMove(id)
	_, move = control.take(true, true)
	if move.id != latest || move.kind != moveSeek {
		t.Fatal("newer ordinary seek was lost")
	}
}

func TestStaleMoveCompletionCannotFinishNewerRequest(t *testing.T) {
	var control transport
	first := control.seek(time.Second)
	control.take(false, true)
	control.finishMove(first)
	latest := control.seek(2 * time.Second)
	if _, next := control.take(false, true); next.id != latest {
		t.Fatal("new request was not delivered")
	}
	pending := control.seek(3 * time.Second)
	if _, next := control.take(false, true); next.id != 0 || control.ready(false, true) {
		t.Fatal("mailbox exceeded its in-flight move limit")
	}
	control.finishMove(first)
	if moving, completed := control.status(); !moving || completed != first {
		t.Fatal("stale completion finished the current move")
	}
	control.finishMove(latest)
	_, next := control.take(false, true)
	if next.id != pending {
		t.Fatal("stale completion lost the pending target")
	}
	control.finishMove(pending)
	control.close()
	control.finishMove(first)
	if moving, completed := control.status(); moving || completed != pending {
		t.Fatal("completion after close changed the final state")
	}
}

func TestApproximateSeekPreemptsInFlightExactSeek(t *testing.T) {
	var control transport
	exactID := control.seek(5 * time.Second)
	_, active := control.takeWithPreempt(true, true, false)
	if active.id != exactID || active.approximate {
		t.Fatalf("unexpected exact seek: %+v", active)
	}
	// Another exact seek does not preempt an in-flight exact seek.
	secondExact := control.seek(6 * time.Second)
	if control.readyWithPreempt(true, false, true) {
		t.Fatal("exact seek unexpectedly preempted in-flight exact seek")
	}
	// Resuming timeline scrubbing with an approximate seek preempts the exact seek immediately.
	approxID := control.seekWithPrecision(7*time.Second, true)
	if approxID <= secondExact || !control.readyWithPreempt(true, false, true) {
		t.Fatal("approximate seek was blocked behind in-flight exact seek")
	}
	_, next := control.takeWithPreempt(true, false, true)
	if next.id != approxID || !next.approximate || next.position != 7*time.Second {
		t.Fatalf("unexpected preempting seek: %+v", next)
	}
	// Late completion of the superseded exact seek must be ignored.
	control.finishMove(exactID)
	if moving, completed := control.status(); !moving || completed != 0 {
		t.Fatalf("superseded exact seek completed active approximate seek: moving=%t completed=%d", moving, completed)
	}
	control.finishMove(approxID)
	if moving, completed := control.status(); moving || completed != approxID {
		t.Fatalf("approximate seek did not complete cleanly: moving=%t completed=%d", moving, completed)
	}
}
