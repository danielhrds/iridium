package editing

import (
	"math"
	"testing"
	"time"
)

func add(t *testing.T, s *Segments, start, end time.Duration) {
	t.Helper()
	if err := s.Add(start, end, 10*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestSegmentsOrderAndHistory(t *testing.T) {
	var s Segments
	add(t, &s, 5*time.Second, 7*time.Second)
	add(t, &s, time.Second, 2*time.Second)
	if start, _ := s.At(0); start != 5*time.Second || s.Duration() != 3*time.Second {
		t.Fatal("add sorted source intervals or lost their duration")
	}
	if !s.Move(1, 0) {
		t.Fatal("move failed")
	}
	if start, _ := s.At(0); start != time.Second || s.Duration() != 3*time.Second {
		t.Fatal("move changed interval timing")
	}
	if err := s.Update(0, 0, time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if !s.Remove(1) || s.Len() != 1 || s.Duration() != time.Second {
		t.Fatal("remove failed")
	}
	for range 5 {
		if !s.Undo() {
			t.Fatal("history lost an edit")
		}
	}
	if s.Len() != 0 || s.Duration() != 0 || s.CanUndo() {
		t.Fatal("undo did not reach empty sequence")
	}
	for range 5 {
		if !s.Redo() {
			t.Fatal("redo lost an edit")
		}
	}
	if start, end := s.At(0); start != 0 || end != time.Second || s.CanRedo() {
		t.Fatal("redo did not restore final sequence")
	}
	s.Undo()
	if !s.Move(1, 0) || s.CanRedo() {
		t.Fatal("new edit retained discarded redo branch")
	}
}

func TestSegmentsValidationAndNoOps(t *testing.T) {
	var s Segments
	add(t, &s, time.Second, 2*time.Second)
	add(t, &s, 2*time.Second, 3*time.Second)
	for _, bounds := range [][2]time.Duration{{time.Second, 2 * time.Second}, {0, 1500 * time.Millisecond}, {1500 * time.Millisecond, 4 * time.Second}, {2 * time.Second, 2 * time.Second}, {-1, time.Second}, {9 * time.Second, 11 * time.Second}} {
		if err := s.Add(bounds[0], bounds[1], 10*time.Second); err == nil {
			t.Fatalf("accepted %v", bounds)
		}
	}
	if err := s.Update(0, 1500*time.Millisecond, 2500*time.Millisecond, 10*time.Second); err == nil {
		t.Fatal("updated into an overlap")
	}
	if s.Remove(-1) || s.Move(0, 2) || s.Move(0, 0) {
		t.Fatal("accepted invalid/no-op edit")
	}
	if err := s.Update(2, 0, time.Second, 10*time.Second); err == nil {
		t.Fatal("updated nonexistent segment")
	}
	if err := s.Update(0, time.Second, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(s.past) != 2 || s.Duration() != 2*time.Second {
		t.Fatal("failed/no-op edits changed history or total")
	}
	if s.Validate(2500*time.Millisecond) == nil {
		t.Fatal("duration refinement hid an out-of-bounds segment")
	}
	s.Remove(1)
	if err := s.Validate(2500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestSegmentsPrecisionAndHistoryBound(t *testing.T) {
	var s Segments
	limit := time.Duration(math.MaxInt64)
	if err := s.Add(limit-100, limit, limit); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(0, limit-100, limit); err != nil {
		t.Fatal(err)
	}
	if s.Duration() != limit {
		t.Fatal("total overflowed or rounded nanosecond boundaries")
	}
	for range historyLimit + 20 {
		s.Move(0, 1)
	}
	count := 0
	for s.Undo() {
		count++
	}
	if count != historyLimit {
		t.Fatalf("retained %d edits, expected %d", count, historyLimit)
	}
	for s.Redo() {
	}
	if s.Duration() != limit {
		t.Fatal("bounded history changed exact duration")
	}
}

func TestSegmentsRejectedEditsKeepRedo(t *testing.T) {
	var s Segments
	add(t, &s, time.Second, 2*time.Second)
	add(t, &s, 3*time.Second, 4*time.Second)
	s.Undo()
	if err := s.Add(time.Second, 2*time.Second, 10*time.Second); err == nil {
		t.Fatal("duplicate range was accepted")
	}
	if err := s.Update(0, time.Second, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if s.Move(0, 0) || s.Remove(1) || !s.Redo() || s.Len() != 2 {
		t.Fatal("failed or unchanged edits destroyed redo history")
	}
	s.Remove(0)
	s.Undo()
	if start, _ := s.At(0); start != time.Second {
		t.Fatal("undo snapshot was modified through the live list")
	}
}

func TestContinuousUpdateIsOneUndoAction(t *testing.T) {
	var s Segments
	add(t, &s, time.Second, 2*time.Second)
	revision := s.Revision()
	s.BeginUpdate(0)
	for n := 1; n <= 200; n++ {
		if err := s.Update(0, time.Second+time.Duration(n), 2*time.Second, 10*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	s.EndUpdate()
	if s.Revision() != revision+200 {
		t.Fatal("live changes did not invalidate previous snapshots")
	}
	if !s.Undo() {
		t.Fatal("drag was not undoable")
	}
	if start, end := s.At(0); start != time.Second || end != 2*time.Second {
		t.Fatal("Undo restored an intermediate drag position")
	}
	if !s.Redo() {
		t.Fatal("drag was not redoable")
	}
	if start, _ := s.At(0); start != time.Second+200 {
		t.Fatal("Redo lost the final nanosecond boundary")
	}
	s.BeginUpdate(0)
	if err := s.Update(0, 1500*time.Millisecond, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	s.EndUpdate()
	s.Undo()
	if start, _ := s.At(0); start != time.Second+200 {
		t.Fatal("separate drags were merged")
	}
}

func TestContinuousUpdateRejectsOverlapAndEndsAtOtherEdits(t *testing.T) {
	var s Segments
	add(t, &s, time.Second, 2*time.Second)
	add(t, &s, 3*time.Second, 4*time.Second)
	s.BeginUpdate(0)
	if err := s.Update(0, time.Second, 3500*time.Millisecond, 10*time.Second); err == nil {
		t.Fatal("continuous edit allowed an overlap")
	}
	s.EndUpdate()
	s.Undo()
	if s.Len() != 1 || !s.CanRedo() {
		t.Fatal("rejected drag added history")
	}
	s.BeginUpdate(0)
	if err := s.Update(0, time.Second, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	s.EndUpdate()
	if !s.Redo() {
		t.Fatal("unchanged drag discarded redo")
	}
	s.BeginUpdate(0)
	if err := s.Update(0, 1500*time.Millisecond, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	add(t, &s, 5*time.Second, 6*time.Second)
	if err := s.Update(0, 1750*time.Millisecond, 2*time.Second, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	s.Undo()
	if start, _ := s.At(0); start != 1500*time.Millisecond || s.Len() != 3 {
		t.Fatal("another edit did not end the update group")
	}
	if !s.Undo() || s.Len() != 2 || !s.Undo() {
		t.Fatal("other edits lost their undo actions")
	}
	if start, _ := s.At(0); start != time.Second {
		t.Fatal("group history was mutated by a later edit")
	}
}
