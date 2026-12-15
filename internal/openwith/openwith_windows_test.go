package openwith

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"video-editor/internal/mediafiles"
)

// The tests write under an isolated HKEY_CURRENT_USER\Software\IridiumTests key and remove it;
// they never touch the real file associations.
func isolatedBase(t *testing.T) string {
	t.Helper()
	base := fmt.Sprintf(`Software\IridiumTests\openwith-%d`, time.Now().UnixNano())
	t.Cleanup(func() {
		if err := deleteTree(base); err != nil {
			t.Error(err)
		}
		_ = deleteTree(`Software\IridiumTests`)
	})
	return base
}

func TestRegisterAndUnregister(t *testing.T) {
	base := isolatedBase(t)
	exe := filepath.Join(t.TempDir(), "iridium.exe")
	if registered, _, err := status(base, exe); err != nil || registered {
		t.Fatalf("fresh key reports registered=%t: %v", registered, err)
	}
	if err := register(base, exe); err != nil {
		t.Fatal(err)
	}
	registered, current, err := status(base, exe)
	if err != nil || !registered || !current {
		t.Fatalf("after register: registered=%t current=%t err=%v", registered, current, err)
	}
	if _, current, _ := status(base, filepath.Join(t.TempDir(), "moved", "iridium.exe")); current {
		t.Fatal("a moved executable reports a current registration")
	}
	want := `"` + exe + `" -viewer "%1"`
	for _, key := range []string{base + `\Classes\Iridium.Video\shell\open\command`, base + `\Classes\Applications\iridium.exe\shell\open\command`} {
		if got, found, err := getString(key, ""); err != nil || !found || got != want {
			t.Fatalf("%s = %q (found=%t, %v), want %q", key, got, found, err, want)
		}
	}
	for _, extension := range mediafiles.VideoExtensions {
		if _, found, err := getString(base+`\Classes\`+extension+`\OpenWithProgids`, "Iridium.Video"); err != nil || !found {
			t.Fatalf("%s is not offered in Open with: %v", extension, err)
		}
		if got, _, _ := getString(base+`\Iridium\Capabilities\FileAssociations`, extension); got != "Iridium.Video" {
			t.Fatalf("Default apps association for %s = %q", extension, got)
		}
	}
	if got, _, _ := getString(base+`\RegisteredApplications`, "Iridium"); got != base+`\Iridium\Capabilities` {
		t.Fatalf("RegisteredApplications = %q", got)
	}

	// Another app's Open with entry for the same extension must survive unregistering.
	if err := setString(base+`\Classes\.mp4\OpenWithProgids`, "Other.Player", ""); err != nil {
		t.Fatal(err)
	}
	if err := unregister(base, exe); err != nil {
		t.Fatal(err)
	}
	if registered, _, err := status(base, exe); err != nil || registered {
		t.Fatalf("after unregister: registered=%t %v", registered, err)
	}
	if _, found, _ := getString(base+`\Classes\.mp4\OpenWithProgids`, "Iridium.Video"); found {
		t.Fatal("Open with entry survived unregister")
	}
	if _, found, _ := getString(base+`\Classes\.mp4\OpenWithProgids`, "Other.Player"); !found {
		t.Fatal("unregister removed another app's Open with entry")
	}
	if _, found, _ := getString(base+`\Iridium\Capabilities`, "ApplicationName"); found {
		t.Fatal("Default apps capabilities survived unregister")
	}
	if err := unregister(base, exe); err != nil {
		t.Fatalf("unregistering twice: %v", err)
	}
}

func TestRegisterRejectsRelativePath(t *testing.T) {
	if err := register(isolatedBase(t), "iridium.exe"); err == nil {
		t.Fatal("relative executable path was registered")
	}
}
