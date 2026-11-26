//go:build native_smoke

package desktop

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func reportFatalAndRead(t *testing.T, err error) string {
	t.Helper()
	type dialog struct {
		text  string
		found bool
	}
	read := make(chan dialog, 1)
	go func() {
		text, found := smokeFatalDialog(5 * time.Second)
		read <- dialog{text, found}
	}()
	ReportFatal(err)
	result := <-read
	if !result.found {
		t.Fatal("fatal error dialog was not shown")
	}
	return result.text
}

func TestReportFatalShowsUnicodeMessage(t *testing.T) {
	message := `open video "D:\vídeo com espaço 試験.mp4": access denied`
	if text := reportFatalAndRead(t, errors.New(message)); text != message {
		t.Fatalf("dialog text = %q, want %q", text, message)
	}
}

func TestReportFatalShowsGraphicsFailure(t *testing.T) {
	defer smokeFailGraphics("")
	watchdog := time.AfterFunc(12*time.Second, func() { smokeWindow(3, 0, 0) })
	defer watchdog.Stop()
	injected := false
	err := Run(func() {
		if !injected {
			injected = true
			smokeFailGraphics("Present")
			smokeWake()
		}
	})
	if !injected || err == nil {
		t.Fatalf("Present failure was not returned: injected=%t err=%v", injected, err)
	}
	text := reportFatalAndRead(t, err)
	for _, want := range []string{"Present failed", "0x887a0005", "Restart the application"} {
		if !strings.Contains(text, want) {
			t.Fatalf("dialog text %q lacks %q", text, want)
		}
	}
	if smokeResources() != 0 {
		t.Fatalf("native host resources survived before the dialog: %d", smokeResources())
	}
}
