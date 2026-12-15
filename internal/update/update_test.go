package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"video-editor/internal/releasekey"
)

func TestVersionsCompareLikeSemanticVersions(t *testing.T) {
	v := func(text string) Version {
		t.Helper()
		parsed, ok := ParseVersion(text)
		if !ok {
			t.Fatalf("%q did not parse", text)
		}
		return parsed
	}
	for _, pair := range [][2]string{{"1.0.1", "1.0.0"}, {"v1.1.0", "1.0.9"}, {"2.0.0", "1.99.99"}, {"1.10.0", "1.9.0"}} {
		if !v(pair[0]).Newer(v(pair[1])) || v(pair[1]).Newer(v(pair[0])) {
			t.Errorf("%s should be newer than %s", pair[0], pair[1])
		}
	}
	if v("1.2.3").Newer(v("v1.2.3")) {
		t.Error("a version is newer than itself")
	}
	for _, bad := range []string{"dev", "1.2", "1.2.3.4", "1.x.3", "1.-1.0", "", "v"} {
		if _, ok := ParseVersion(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// fakeRelease serves a signed release whose files are given by path, with the archive line the
// release script also writes.
type fakeRelease struct {
	server  *httptest.Server
	key     *releasekey.Key
	files   map[string][]byte
	tag     string
	sums    []byte
	sig     []byte
	served  map[string][]byte
	present map[string]bool
}

func newFakeRelease(t *testing.T, tag string, files map[string][]byte) *fakeRelease {
	t.Helper()
	key, err := releasekey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRelease{key: key, files: files, tag: tag, served: map[string][]byte{}, present: map[string]bool{}}
	var names []string
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var sums strings.Builder
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		f.served[AssetName(name)] = files[name]
	}
	archive := sha256.Sum256([]byte("zip"))
	fmt.Fprintf(&sums, "%s  iridium-windows-x64.zip\n", hex.EncodeToString(archive[:]))
	f.sums = []byte(sums.String())
	f.sig = key.Sign(f.sums)
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeRelease) serve(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/download/")
	switch {
	case r.URL.Path == "/latest":
		type a struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		}
		assets := []a{{ChecksumsName, f.server.URL + "/download/" + ChecksumsName, int64(len(f.sums))}, {SignatureName, f.server.URL + "/download/" + SignatureName, int64(len(f.sig))}}
		for asset, data := range f.served {
			assets = append(assets, a{asset, f.server.URL + "/download/" + asset, int64(len(data))})
		}
		json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "body": "notes", "html_url": "https://example/release", "assets": assets})
	case name == ChecksumsName:
		w.Write(f.sums)
	case name == SignatureName:
		w.Write(f.sig)
	default:
		data, ok := f.served[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		f.present[name] = true
		w.Write(data)
	}
}

func (f *fakeRelease) client() *Client {
	return &Client{HTTP: f.server.Client(), LatestURL: f.server.URL + "/latest", PublicKey: f.key.PublicKey()}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpdateDownloadsOnlyChangedFilesAndSwapsThem(t *testing.T) {
	install := t.TempDir()
	writeFiles(t, install, map[string]string{"iridium.exe": "old exe", "libmpv-2.dll": "same dll"})
	release := newFakeRelease(t, "v1.1.0", map[string][]byte{
		"iridium.exe":                       []byte("new exe"),
		"libmpv-2.dll":                      []byte("same dll"),
		"third_party/licenses/new-tool.txt": []byte("license"),
	})
	client := release.client()
	ctx := context.Background()
	latest, err := client.Latest(ctx)
	if err != nil || latest.Version != (Version{1, 1, 0}) {
		t.Fatalf("latest = %+v, %v", latest, err)
	}
	plan, err := client.Prepare(ctx, latest, install)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range plan.Files {
		paths = append(paths, f.Path)
	}
	sort.Strings(paths)
	if strings.Join(paths, ",") != "iridium.exe,third_party/licenses/new-tool.txt" || plan.Bytes != int64(len("new exe")+len("license")) {
		t.Fatalf("plan = %v (%d bytes), want only the changed files", paths, plan.Bytes)
	}
	staging := t.TempDir()
	var last int64
	if err := client.Download(ctx, plan, staging, func(done int64) { last = done }); err != nil {
		t.Fatal(err)
	}
	if last != plan.Bytes || release.present[AssetName("libmpv-2.dll")] {
		t.Fatalf("progress ended at %d of %d; unchanged DLL downloaded: %t", last, plan.Bytes, release.present["libmpv-2.dll"])
	}
	if err := Install(plan, staging, install); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"iridium.exe": "new exe", "libmpv-2.dll": "same dll", "third_party/licenses/new-tool.txt": "license", "iridium.exe" + oldSuffix: "old exe"} {
		got, err := os.ReadFile(filepath.Join(install, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	CleanUp(install)
	if _, err := os.Stat(filepath.Join(install, "iridium.exe"+oldSuffix)); !os.IsNotExist(err) {
		t.Fatal("the replaced executable survived the clean-up")
	}
	if plan, err := client.Prepare(ctx, latest, install); err != nil || len(plan.Files) != 0 {
		t.Fatalf("after installing, the plan still has %d files (%v)", len(plan.Files), err)
	}
}

func TestUpdateRefusesUntrustedReleases(t *testing.T) {
	install := t.TempDir()
	writeFiles(t, install, map[string]string{"iridium.exe": "old exe"})
	ctx := context.Background()

	release := newFakeRelease(t, "v1.1.0", map[string][]byte{"iridium.exe": []byte("new exe")})
	other, _ := releasekey.Generate()
	client := release.client()
	client.PublicKey = other.PublicKey()
	latest, err := client.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Prepare(ctx, latest, install); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("a release signed with another key was trusted: %v", err)
	}

	client.PublicKey = release.key.PublicKey()
	plan, err := client.Prepare(ctx, latest, install)
	if err != nil {
		t.Fatal(err)
	}
	release.served["iridium.exe"] = []byte("evil exe") // same size, different content
	if err := client.Download(ctx, plan, t.TempDir(), func(int64) {}); err == nil {
		t.Fatal("a file that does not match the signed checksum was accepted")
	}
	if got, _ := os.ReadFile(filepath.Join(install, "iridium.exe")); string(got) != "old exe" {
		t.Fatal("a refused download touched the install")
	}
}

func TestReleaseNeedsSignedChecksumsAndAPublishedVersion(t *testing.T) {
	release := func(tag string, draft bool, assets ...string) []byte {
		var list []map[string]any
		for _, name := range assets {
			list = append(list, map[string]any{"name": name, "browser_download_url": "https://x/" + name, "size": 1})
		}
		data, _ := json.Marshal(map[string]any{"tag_name": tag, "draft": draft, "assets": list})
		return data
	}
	if _, err := parseRelease(release("v1.1.0", false, ChecksumsName, SignatureName)); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"unsigned": release("v1.1.0", false, ChecksumsName),
		"no sums":  release("v1.1.0", false, SignatureName),
		"draft":    release("v1.1.0", true, ChecksumsName, SignatureName),
		"tag":      release("nightly", false, ChecksumsName, SignatureName),
	} {
		if _, err := parseRelease(data); err == nil {
			t.Errorf("%s release was accepted", name)
		}
	}
}

func TestChecksumsRejectUnsafePaths(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for _, name := range []string{"../evil.exe", "/abs.exe", `dir\x.exe`, "C:x.exe", "a/../b.exe", "./a.exe"} {
		if _, err := parseChecksums([]byte(sum + "  " + name + "\n")); err == nil {
			t.Errorf("unsafe path %q was accepted", name)
		}
	}
	if _, err := parseChecksums([]byte(sum + "  a.exe\n" + sum + "  a.exe\n")); err == nil {
		t.Error("a duplicated path was accepted")
	}
	files, err := parseChecksums([]byte(sum + "  third_party/licenses/x.txt\n"))
	if err != nil || len(files) != 1 || files[0].Path != "third_party/licenses/x.txt" {
		t.Fatalf("nested path: %+v %v", files, err)
	}
}

func TestInstallRollsBackOnFailure(t *testing.T) {
	install := t.TempDir()
	writeFiles(t, install, map[string]string{"iridium.exe": "old exe", "ffmpeg.exe": "old ffmpeg"})
	staging := t.TempDir()
	writeFiles(t, staging, map[string]string{"iridium.exe": "new exe"}) // ffmpeg.exe is missing
	plan := Plan{Files: []File{{Path: "iridium.exe"}, {Path: "ffmpeg.exe"}}}
	if err := Install(plan, staging, install); err == nil {
		t.Fatal("an incomplete staging folder installed")
	}
	for name, want := range map[string]string{"iridium.exe": "old exe", "ffmpeg.exe": "old ffmpeg"} {
		if got, err := os.ReadFile(filepath.Join(install, name)); err != nil || string(got) != want {
			t.Fatalf("%s = %q after rollback, want %q (%v)", name, got, want, err)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(install, "*"+oldSuffix)); len(matches) != 0 {
		t.Fatalf("rollback left %v", matches)
	}
}
