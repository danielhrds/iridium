package shortcuts

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Action uint8

const (
	Split Action = iota
	Delete
	Undo
	Redo
	PlayPause
	PreviousFrame
	NextFrame
	PauseHere
	PreviousVideo
	NextVideo
	ActionCount
)

func (a Action) String() string {
	return [...]string{"Split", "Delete", "Undo", "Redo", "Play / stop", "Previous frame", "Next frame", "Pause here", "Previous video", "Next video"}[a]
}

type Chord struct {
	Key   string `json:"key"`
	Ctrl  bool   `json:"ctrl"`
	Shift bool   `json:"shift"`
	Alt   bool   `json:"alt"`
}

func (c Chord) String() string {
	if c.Key == "" {
		return "Unassigned"
	}
	var label strings.Builder
	if c.Ctrl {
		label.WriteString("Ctrl+")
	}
	if c.Shift {
		label.WriteString("Shift+")
	}
	if c.Alt {
		label.WriteString("Alt+")
	}
	label.WriteString(c.Key)
	return label.String()
}

func (c Chord) Validate() error {
	if c == (Chord{}) {
		return nil
	}
	if !slices.Contains(keys[:], c.Key) {
		return errors.New("unsupported shortcut key")
	}
	if c.Alt && c.Key == "F4" || c.Ctrl && c.Alt && c.Key == "Delete" {
		return errors.New("this combination is reserved by Windows")
	}
	return nil
}

type Binding struct {
	Primary   Chord `json:"primary"`
	Alternate Chord `json:"alternate"`
}

func (b *Binding) Slot(slot int) *Chord {
	if slot == 0 {
		return &b.Primary
	}
	if slot == 1 {
		return &b.Alternate
	}
	panic("invalid shortcut slot")
}

func (b Binding) String() string {
	if b.Primary.Key == "" {
		return b.Alternate.String()
	}
	if b.Alternate.Key == "" {
		return b.Primary.String()
	}
	return b.Primary.String() + " / " + b.Alternate.String()
}

type Bindings struct {
	Split         Binding `json:"split"`
	Delete        Binding `json:"delete"`
	Undo          Binding `json:"undo"`
	Redo          Binding `json:"redo"`
	PlayPause     Binding `json:"play_pause"`
	PreviousFrame Binding `json:"previous_frame"`
	NextFrame     Binding `json:"next_frame"`
	PauseHere     Binding `json:"pause_here"`
	PreviousVideo Binding `json:"previous_video"`
	NextVideo     Binding `json:"next_video"`
}

func Defaults() Bindings {
	return Bindings{
		Split:         Binding{Primary: Chord{Key: "S"}},
		Delete:        Binding{Primary: Chord{Key: "Backspace"}, Alternate: Chord{Key: "Delete"}},
		Undo:          Binding{Primary: Chord{Key: "Z", Ctrl: true}},
		Redo:          Binding{Primary: Chord{Key: "Y", Ctrl: true}},
		PlayPause:     Binding{Primary: Chord{Key: "Space"}},
		PreviousFrame: Binding{Primary: Chord{Key: "Left"}, Alternate: Chord{Key: ","}},
		NextFrame:     Binding{Primary: Chord{Key: "Right"}, Alternate: Chord{Key: "."}},
		PauseHere:     Binding{Primary: Chord{Key: "K"}},
		PreviousVideo: Binding{Primary: Chord{Key: "Left", Ctrl: true}},
		NextVideo:     Binding{Primary: Chord{Key: "Right", Ctrl: true}},
	}
}

func (b *Bindings) For(action Action) *Binding {
	switch action {
	case Split:
		return &b.Split
	case Delete:
		return &b.Delete
	case Undo:
		return &b.Undo
	case Redo:
		return &b.Redo
	case PlayPause:
		return &b.PlayPause
	case PreviousFrame:
		return &b.PreviousFrame
	case NextFrame:
		return &b.NextFrame
	case PauseHere:
		return &b.PauseHere
	case PreviousVideo:
		return &b.PreviousVideo
	case NextVideo:
		return &b.NextVideo
	default:
		panic("invalid shortcut action")
	}
}

func (b Bindings) Validate() error {
	var seen [ActionCount * 2]Chord
	var owners [ActionCount * 2]Action
	count := 0
	for action := Action(0); action < ActionCount; action++ {
		binding := b.For(action)
		for _, chord := range [...]Chord{binding.Primary, binding.Alternate} {
			if err := chord.Validate(); err != nil {
				return fmt.Errorf("%s: %w", action, err)
			}
			if chord.Key == "" {
				continue
			}
			for i, existing := range seen[:count] {
				if existing == chord {
					return fmt.Errorf("%s conflicts: %s and %s", chord, owners[i], action)
				}
			}
			seen[count], owners[count] = chord, action
			count++
		}
	}
	return nil
}

var keys = [...]string{
	"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L", "M",
	"N", "O", "P", "Q", "R", "S", "T", "U", "V", "W", "X", "Y", "Z",
	"0", "1", "2", "3", "4", "5", "6", "7", "8", "9",
	"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12",
	"Space", "Backspace", "Delete", "Insert", "Home", "End", "PageUp", "PageDown",
	"Left", "Right", "Up", "Down", ",", ".", "/", ";", "'", "[", "]", "\\", "-", "=", "`",
}

func Keys() []string { return slices.Clone(keys[:]) }
