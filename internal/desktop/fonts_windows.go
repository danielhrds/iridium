package desktop

/*
#include "native_windows.h"
*/
import "C"

import (
	_ "embed"
	"errors"
	"unsafe"
)

//go:embed assets/fonts/DMSans-Regular.ttf
var fontDMSansRegular []byte

//go:embed assets/fonts/DMSans-SemiBold.ttf
var fontDMSansSemiBold []byte

//go:embed assets/fonts/DMSans-Medium.ttf
var fontDMSansMedium []byte

//go:embed assets/fonts/DMMono-Regular.ttf
var fontDMMonoRegular []byte

//go:embed assets/fonts/DMMono-Medium.ttf
var fontDMMonoMedium []byte

//go:embed assets/fonts/lucide.ttf
var fontLucide []byte

// loadEmbeddedFonts copies the embedded TTF blobs into Dear ImGui's dynamic font
// atlas on the host OS thread. No Go pointers are retained on the C side.
func loadEmbeddedFonts() error {
	if len(fontDMSansRegular) == 0 || len(fontDMSansSemiBold) == 0 || len(fontDMSansMedium) == 0 ||
		len(fontDMMonoRegular) == 0 || len(fontDMMonoMedium) == 0 || len(fontLucide) == 0 {
		return errors.New("embedded font data is missing")
	}
	ok := C.host_load_fonts(
		unsafe.Pointer(&fontDMSansRegular[0]), C.int(len(fontDMSansRegular)),
		unsafe.Pointer(&fontDMSansSemiBold[0]), C.int(len(fontDMSansSemiBold)),
		unsafe.Pointer(&fontDMSansMedium[0]), C.int(len(fontDMSansMedium)),
		unsafe.Pointer(&fontDMMonoRegular[0]), C.int(len(fontDMMonoRegular)),
		unsafe.Pointer(&fontDMMonoMedium[0]), C.int(len(fontDMMonoMedium)),
		unsafe.Pointer(&fontLucide[0]), C.int(len(fontLucide)),
	)
	if ok == 0 {
		return nativeError()
	}
	return nil
}
