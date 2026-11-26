package project

import "reflect"

// SameEdits reports whether a and b describe the same edit of the same source.
// Export settings and the In/Out selection are excluded: preferences already
// persist export settings, and the selection is navigation state.
func SameEdits(a, b Document) bool {
	return a.Source == b.Source &&
		equivalent(reflect.ValueOf(a.Ranges), reflect.ValueOf(b.Ranges)) &&
		equivalent(reflect.ValueOf(a.Audio), reflect.ValueOf(b.Audio)) &&
		equivalent(reflect.ValueOf(a.Gains), reflect.ValueOf(b.Gains)) &&
		equivalent(reflect.ValueOf(a.Detachments), reflect.ValueOf(b.Detachments)) &&
		equivalent(reflect.ValueOf(a.ImportedAudio), reflect.ValueOf(b.ImportedAudio)) &&
		a.Video == b.Video
}

// equivalent is reflect.DeepEqual except that nil and empty slices or maps
// match, because edit state may use either for "nothing".
func equivalent(a, b reflect.Value) bool {
	if a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := range a.Len() {
			if !equivalent(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if a.Len() != b.Len() {
			return false
		}
		for _, key := range a.MapKeys() {
			other := b.MapIndex(key)
			if !other.IsValid() || !equivalent(a.MapIndex(key), other) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for i := range a.NumField() {
			if !equivalent(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return equivalent(a.Elem(), b.Elem())
	default:
		return a.Equal(b)
	}
}
