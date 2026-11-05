package shortcuts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefaultBindings(t *testing.T) {
	b := Defaults()
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	want := [...]Binding{
		{Primary: Chord{Key: "S"}},
		{Primary: Chord{Key: "Backspace"}, Alternate: Chord{Key: "Delete"}},
		{Primary: Chord{Key: "Z", Ctrl: true}},
		{Primary: Chord{Key: "Y", Ctrl: true}},
		{Primary: Chord{Key: "Space"}},
		{Primary: Chord{Key: ","}},
		{Primary: Chord{Key: "."}},
	}
	for action := Action(0); action < ActionCount; action++ {
		if *b.For(action) != want[action] {
			t.Errorf("%s default changed: %+v", action, b.For(action))
		}
	}
}

func TestBindingValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Bindings)
		valid  bool
	}{
		{"cross action conflict", func(b *Bindings) { b.Split.Primary = b.PlayPause.Primary }, false},
		{"alternate conflict", func(b *Bindings) { b.Split.Alternate = b.Delete.Alternate }, false},
		{"same action conflict", func(b *Bindings) { b.Delete.Alternate = b.Delete.Primary }, false},
		{"different modifiers", func(b *Bindings) { b.Split.Primary = Chord{Key: "Space", Shift: true} }, true},
		{"unassigned", func(b *Bindings) { b.Delete = Binding{} }, true},
		{"modifier without key", func(b *Bindings) { b.Split.Primary = Chord{Ctrl: true} }, false},
		{"unknown key", func(b *Bindings) { b.Split.Primary.Key = "unknown" }, false},
		{"escape reserved", func(b *Bindings) { b.Split.Primary.Key = "Escape" }, false},
		{"enter reserved", func(b *Bindings) { b.Split.Primary.Key = "Enter" }, false},
		{"tab reserved", func(b *Bindings) { b.Split.Primary.Key = "Tab" }, false},
		{"system close reserved", func(b *Bindings) { b.Split.Primary = Chord{Key: "F4", Alt: true} }, false},
		{"system interrupt reserved", func(b *Bindings) { b.Split.Primary = Chord{Key: "Delete", Ctrl: true, Alt: true} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Defaults()
			tc.change(&b)
			if err := b.Validate(); (err == nil) != tc.valid {
				t.Fatalf("valid=%t: %v", tc.valid, err)
			}
		})
	}
	b := Defaults()
	b.Split.Primary = b.Delete.Alternate
	if err := b.Validate(); err == nil || !strings.Contains(err.Error(), "Split") || !strings.Contains(err.Error(), "Delete") {
		t.Fatalf("conflict did not identify both actions: %v", err)
	}
}

func TestBindingsRoundTripAndSupportedKeys(t *testing.T) {
	b := Defaults()
	b.Undo, b.Delete = Binding{}, Binding{Alternate: Chord{Key: "D", Ctrl: true, Shift: true}}
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	got := Defaults()
	if err := json.Unmarshal(data, &got); err != nil || got != b {
		t.Fatalf("disabled keys or modifiers changed on reload: %+v, %v", got, err)
	}
	seen := map[string]bool{}
	for _, key := range Keys() {
		if seen[key] || (Chord{Key: key}).Validate() != nil {
			t.Fatalf("invalid supported key %q", key)
		}
		seen[key] = true
	}
}
