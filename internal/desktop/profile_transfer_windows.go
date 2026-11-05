package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	"context"
	"errors"

	"video-editor/internal/preferences"
)

type profileTransfer struct {
	exporting bool
	profile   preferences.ExportProfile
	cancel    context.CancelFunc
	err       error
}

func (p *profileTransfer) transfer(ctx context.Context, path string) {
	if p.exporting {
		p.err = preferences.WriteProfile(ctx, path, p.profile)
	} else {
		p.profile, p.err = preferences.ReadProfile(ctx, path)
	}
}

func (v *Preview) requestProfileTransfer(profile *preferences.ExportProfile) {
	if v.closing || v.picker != nil || v.wantDialog || v.project.task != nil || v.destination.conflict != nil || v.exportBusy() {
		return
	}
	transfer := &profileTransfer{}
	var save C.int
	if profile != nil {
		transfer.exporting, transfer.profile = true, *profile
		save = 1
	}
	if !v.startPicker(&filePicker{native: C.picker_create_profile(C.host_window_handle(), save), profile: transfer}) {
		v.profiles.status = "Cannot allocate profile file picker."
	}
}

func (v *Preview) finishProfileTransfer(status int, transfer *profileTransfer, diagnostic string) {
	u := &v.profiles
	if status < 0 {
		u.status = diagnostic
	}
	if status != 1 {
		return
	}
	if transfer.exporting {
		if transfer.err != nil {
			u.status = "Could not export profile: " + transfer.err.Error()
		} else {
			u.status = "Exported profile " + transfer.profile.Name
		}
		return
	}
	if transfer.err != nil {
		u.status = "Could not import profile: " + transfer.err.Error()
		return
	}
	profile := transfer.profile
	err := v.addExportProfile(profile)
	switch {
	case errors.Is(err, preferences.ErrProfileNameInUse):
		u.imported, u.name, u.validation = &profile, profile.Name, ""
	case err != nil:
		u.status = "Could not import profile: " + err.Error()
	default:
		u.status = "Imported profile " + profile.Name
	}
}
