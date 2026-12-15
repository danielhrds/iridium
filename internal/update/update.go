// Package update installs new releases from GitHub. The app asks for the latest release; when it
// is newer and the person agrees, it downloads the release's SHA256SUMS.txt and its signature,
// trusts the release only when the signature checks out with the release key built in here, and
// downloads only the files whose signed checksum differs from the installed copy. Each download
// must match its signed checksum before anything is replaced. Files are swapped by renaming, which
// Windows allows for a running executable and loaded DLLs, and the swap rolls back on failure.
//
// Nothing but the requests themselves reaches GitHub: no name, path or project information.
package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"video-editor/internal/releasekey"
)

const (
	// LatestReleaseURL is GitHub's API address for the newest published release.
	LatestReleaseURL = "https://api.github.com/repos/danielhrds/iridium/releases/latest"
	ChecksumsName    = "SHA256SUMS.txt"
	SignatureName    = ChecksumsName + ".sig"
	// oldSuffix marks a replaced file kept until the next start, so a failed swap can roll back.
	oldSuffix = ".update-old"
	maxSmall  = 1 << 20
	maxFile   = 512 << 20
)

//go:embed release_key.txt
var releaseKey string

// version is set at build time with -ldflags "-X video-editor/internal/update.version=1.2.3".
var version = "dev"

// ReleasePublicKey returns the public release key built into the app, or "" when there is none.
func ReleasePublicKey() string { return strings.TrimSpace(releaseKey) }

// CurrentVersion returns the version built into the app, or "dev" for development builds.
func CurrentVersion() string { return version }

// Available reports whether this build can install updates: it needs a release version and key.
func Available() bool {
	_, ok := ParseVersion(version)
	return ok && ReleasePublicKey() != ""
}

// Version is a release version, major.minor.patch.
type Version struct{ Major, Minor, Patch int }

// ParseVersion reads "1.2.3" or "v1.2.3".
func ParseVersion(text string) (Version, bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(text), "v"), ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var numbers [3]int
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part == "" {
			return Version{}, false
		}
		numbers[i] = n
	}
	return Version{numbers[0], numbers[1], numbers[2]}, true
}

// Newer reports whether v comes after other.
func (v Version) Newer(other Version) bool {
	if v.Major != other.Major {
		return v.Major > other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor > other.Minor
	}
	return v.Patch > other.Patch
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// Release is a published GitHub release that carries signed checksums.
type Release struct {
	Version Version
	Tag     string
	Notes   string
	Page    string
	assets  map[string]asset
}

type asset struct {
	url  string
	size int64
}

func parseRelease(data []byte) (Release, error) {
	var raw struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Page       string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Release{}, fmt.Errorf("unreadable release information: %w", err)
	}
	v, ok := ParseVersion(raw.Tag)
	if !ok || raw.Draft || raw.Prerelease {
		return Release{}, fmt.Errorf("the latest release %q is not a published version", raw.Tag)
	}
	r := Release{Version: v, Tag: raw.Tag, Notes: raw.Body, Page: raw.Page, assets: make(map[string]asset, len(raw.Assets))}
	for _, a := range raw.Assets {
		if strings.HasPrefix(a.URL, "https://") {
			r.assets[a.Name] = asset{a.URL, a.Size}
		}
	}
	if _, ok := r.assets[ChecksumsName]; !ok {
		return Release{}, errors.New("the release has no signed checksums; it cannot be installed as an update")
	}
	if _, ok := r.assets[SignatureName]; !ok {
		return Release{}, errors.New("the release is not signed; it cannot be installed as an update")
	}
	return r, nil
}

// Client talks to GitHub. Tests point it at a local server.
type Client struct {
	HTTP      *http.Client
	LatestURL string
	PublicKey string
}

// NewClient returns a client for the real releases and the built-in key.
func NewClient() *Client {
	return &Client{HTTP: &http.Client{Timeout: 60 * time.Second}, LatestURL: LatestReleaseURL, PublicKey: ReleasePublicKey()}
}

func (c *Client) get(ctx context.Context, url string, limit int64) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "iridium-updater")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GitHub answered %s", response.Status)
	}
	if response.ContentLength > limit {
		response.Body.Close()
		return nil, errors.New("the download is larger than expected")
	}
	return response.Body, nil
}

func (c *Client) small(ctx context.Context, url string) ([]byte, error) {
	body, err := c.get(ctx, url, maxSmall)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, maxSmall+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSmall {
		return nil, errors.New("the download is larger than expected")
	}
	return data, nil
}

// Latest returns the newest published release.
func (c *Client) Latest(ctx context.Context) (Release, error) {
	data, err := c.small(ctx, c.LatestURL)
	if err != nil {
		return Release{}, err
	}
	return parseRelease(data)
}

// File is one installed file the release replaces.
type File struct {
	Path string // relative to the install folder, with forward slashes
	Hash [sha256.Size]byte
	Size int64
	url  string
}

// Plan lists the files a release changes in an install folder.
type Plan struct {
	Release Release
	Files   []File
	Bytes   int64
}

// AssetName is the release asset that carries the file at path: GitHub assets have flat names,
// so folders are joined with "__".
func AssetName(path string) string { return strings.ReplaceAll(path, "/", "__") }

// Prepare checks the release signature and compares the signed checksums with installDir.
func (c *Client) Prepare(ctx context.Context, release Release, installDir string) (Plan, error) {
	if c.PublicKey == "" {
		return Plan{}, errors.New("this build has no release key")
	}
	sums, err := c.small(ctx, release.assets[ChecksumsName].url)
	if err != nil {
		return Plan{}, err
	}
	signature, err := c.small(ctx, release.assets[SignatureName].url)
	if err != nil {
		return Plan{}, err
	}
	if !releasekey.Verify(c.PublicKey, sums, signature) {
		return Plan{}, errors.New("the release is not signed with Iridium's release key; nothing was installed")
	}
	entries, err := parseChecksums(sums)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{Release: release}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Path, ".zip") {
			continue // the archive is for new installs; updates fetch the files themselves
		}
		if local, err := hashFile(filepath.Join(installDir, filepath.FromSlash(entry.Path))); err == nil && local == entry.Hash {
			continue
		}
		a, ok := release.assets[AssetName(entry.Path)]
		if !ok {
			return Plan{}, fmt.Errorf("the release lists %s but does not carry it", entry.Path)
		}
		if a.size <= 0 || a.size > maxFile {
			return Plan{}, fmt.Errorf("%s has an unexpected size", entry.Path)
		}
		entry.Size, entry.url = a.size, a.url
		plan.Files = append(plan.Files, entry)
		plan.Bytes += a.size
	}
	return plan, nil
}

func parseChecksums(data []byte) ([]File, error) {
	var files []File
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		sum, name, ok := strings.Cut(line, "  ")
		raw, err := hex.DecodeString(sum)
		if !ok || err != nil || len(raw) != sha256.Size {
			return nil, fmt.Errorf("damaged checksum line %q", line)
		}
		name = strings.TrimPrefix(strings.TrimSpace(name), "*")
		clean := path.Clean(name)
		if clean != name || path.IsAbs(clean) || strings.HasPrefix(clean, "../") || clean == ".." || strings.ContainsAny(clean, `\:`) {
			return nil, fmt.Errorf("unsafe path %q in the checksums", name)
		}
		if seen[clean] {
			return nil, fmt.Errorf("%s is listed twice", clean)
		}
		seen[clean] = true
		var file File
		file.Path = clean
		copy(file.Hash[:], raw)
		files = append(files, file)
	}
	return files, scanner.Err()
}

func hashFile(name string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := os.Open(name)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// Download fetches the plan's files into staging, each checked against its signed checksum.
// progress receives the bytes written so far.
func (c *Client) Download(ctx context.Context, plan Plan, staging string, progress func(int64)) error {
	var done int64
	for _, file := range plan.Files {
		target := filepath.Join(staging, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := c.downloadFile(ctx, file, target, func(n int64) { progress(done + n) }); err != nil {
			return fmt.Errorf("%s: %w", file.Path, err)
		}
		done += file.Size
	}
	return nil
}

func (c *Client) downloadFile(ctx context.Context, file File, target string, progress func(int64)) error {
	body, err := c.get(ctx, file.url, file.Size)
	if err != nil {
		return err
	}
	defer body.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(out, h, &progressWriter{report: progress}), io.LimitReader(body, file.Size+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if written != file.Size || !bytes.Equal(h.Sum(nil), file.Hash[:]) {
		os.Remove(target)
		return errors.New("the download does not match the signed checksum")
	}
	return nil
}

// progressWriter reports the running total of bytes written.
type progressWriter struct {
	written int64
	report  func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.written += int64(len(b))
	p.report(p.written)
	return len(b), nil
}

// Install moves the staged files into installDir. Replaced files are kept with oldSuffix until
// CleanUp runs at the next start; if any step fails, every file is put back as it was.
func Install(plan Plan, staging, installDir string) error {
	type move struct{ target, old string }
	var done []move
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			m := done[i]
			os.Remove(m.target)
			if m.old != "" {
				os.Rename(m.old, m.target)
			}
		}
	}
	for _, file := range plan.Files {
		source := filepath.Join(staging, filepath.FromSlash(file.Path))
		target := filepath.Join(installDir, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			rollback()
			return err
		}
		m := move{target: target}
		if _, err := os.Stat(target); err == nil {
			m.old = target + oldSuffix
			os.Remove(m.old)
			if err := os.Rename(target, m.old); err != nil {
				rollback()
				return fmt.Errorf("cannot replace %s: %w", file.Path, err)
			}
		}
		if err := os.Rename(source, target); err != nil {
			if m.old != "" {
				os.Rename(m.old, target)
			}
			rollback()
			return fmt.Errorf("cannot install %s: %w", file.Path, err)
		}
		done = append(done, m)
	}
	return nil
}

// CleanUp removes the files a previous update replaced. Files still in use stay for next time.
func CleanUp(installDir string) {
	filepath.WalkDir(installDir, func(name string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(name, oldSuffix) {
			os.Remove(name)
		}
		return nil
	})
}

// Writable reports whether the app can replace files in installDir.
func Writable(installDir string) bool {
	f, err := os.CreateTemp(installDir, ".update-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}
