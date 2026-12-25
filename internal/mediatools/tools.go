package mediatools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type Paths struct {
	FFmpeg  string
	FFprobe string
}

type Binary struct {
	Path          string `json:"path"`
	Version       string `json:"version"`
	Configuration string `json:"configuration"`
	License       string `json:"license"`
}

type Capability struct {
	Name        string `json:"name"`
	Flags       string `json:"flags"`
	Description string `json:"description"`
}

type Capabilities struct {
	Codecs   []Capability `json:"codecs"`
	Encoders []Capability `json:"encoders"`
	Decoders []Capability `json:"decoders"`
	Demuxers []Capability `json:"demuxers"`
	Muxers   []Capability `json:"muxers"`
}

type Report struct {
	FFmpeg       Binary       `json:"ffmpeg"`
	FFprobe      Binary       `json:"ffprobe"`
	Capabilities Capabilities `json:"ffmpeg_capabilities"`
}

// ResolveFFprobe locates ffprobe without spawning it to query version and license.
func ResolveFFprobe(explicit string) (string, error) {
	return resolveBinary("ffprobe", explicit)
}

// ResolveFFmpeg locates ffmpeg without spawning it to query version and license.
func ResolveFFmpeg(explicit string) (string, error) {
	return resolveBinary("ffmpeg", explicit)
}

// DiscoverFFprobe resolves and validates ffprobe without inventorying FFmpeg.
func DiscoverFFprobe(ctx context.Context, explicit string) (Binary, error) {
	return discoverBinary(ctx, "ffprobe", explicit)
}

func DiscoverFFmpeg(ctx context.Context, explicit string) (Binary, error) {
	return discoverBinary(ctx, "ffmpeg", explicit)
}

func resolveBinary(name, explicit string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return findTool(name, explicit, filepath.Dir(executable))
}

func Encoders(ctx context.Context, ffmpeg string) ([]Capability, error) {
	output, err := query(ctx, ffmpeg, "-hide_banner", "-encoders")
	if err != nil {
		return nil, err
	}
	encoders, err := parseCapabilities(string(output), "Encoders:", 6)
	if err != nil {
		return nil, fmt.Errorf("ffmpeg at %q: unsupported encoder response: %w", ffmpeg, err)
	}
	return encoders, nil
}

func discoverBinary(ctx context.Context, name, explicit string) (Binary, error) {
	path, err := resolveBinary(name, explicit)
	if err != nil {
		return Binary{}, err
	}
	return inspectBinary(ctx, name, path)
}

// Inspect inventories compiled capabilities; it does not validate hardware or media files.
func Inspect(ctx context.Context, paths Paths) (Report, error) {
	executable, err := os.Executable()
	if err != nil {
		return Report{}, fmt.Errorf("locate application directory: %w", err)
	}
	directory := filepath.Dir(executable)
	ffmpeg, err := findTool("ffmpeg", paths.FFmpeg, directory)
	if err != nil {
		return Report{}, err
	}
	ffprobe, err := findTool("ffprobe", paths.FFprobe, directory)
	if err != nil {
		return Report{}, err
	}

	var report Report
	report.FFmpeg, err = inspectBinary(ctx, "ffmpeg", ffmpeg)
	if err != nil {
		return Report{}, err
	}
	report.FFprobe, err = inspectBinary(ctx, "ffprobe", ffprobe)
	if err != nil {
		return Report{}, err
	}

	queries := []struct {
		option string
		header string
		width  int
		target *[]Capability
	}{
		{"-codecs", "Codecs:", 6, &report.Capabilities.Codecs},
		{"-encoders", "Encoders:", 6, &report.Capabilities.Encoders},
		{"-decoders", "Decoders:", 6, &report.Capabilities.Decoders},
		{"-demuxers", "Formats:", 0, &report.Capabilities.Demuxers},
		{"-muxers", "Formats:", 0, &report.Capabilities.Muxers},
	}
	for _, item := range queries {
		output, err := query(ctx, ffmpeg, "-hide_banner", item.option)
		if err != nil {
			return Report{}, err
		}
		*item.target, err = parseCapabilities(string(output), item.header, item.width)
		if err != nil {
			return Report{}, fmt.Errorf("ffmpeg at %q: unsupported %s response: %w", ffmpeg, item.option, err)
		}
	}
	return report, nil
}

func findTool(name, explicit, directory string) (string, error) {
	resolve := func(path string) (string, error) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return exec.LookPath(absolute)
	}
	if explicit != "" {
		path, err := resolve(explicit)
		if err != nil {
			return "", fmt.Errorf("%s path %q is unusable; provide a runnable executable with -%s: %w", name, explicit, name, err)
		}
		return path, nil
	}

	filename := name
	if runtime.GOOS == "windows" {
		filename += ".exe"
	}
	candidate := filepath.Join(directory, filename)
	if _, err := os.Stat(candidate); err == nil {
		path, err := resolve(candidate)
		if err != nil {
			return "", fmt.Errorf("%s beside the application at %q is unusable: %w", name, candidate, err)
		}
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect %s beside the application at %q: %w", name, candidate, err)
	}

	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s was not found as a runnable tool beside the application or in PATH; install it or provide -%s with its path: %w", name, name, err)
	}
	return filepath.Abs(path)
}

func inspectBinary(ctx context.Context, name, path string) (Binary, error) {
	output, err := query(ctx, path, "-hide_banner", "-version")
	if err != nil {
		return Binary{}, err
	}
	version, configuration, err := parseVersion(string(output), name)
	if err != nil {
		return Binary{}, fmt.Errorf("%s at %q is unsupported: %w", name, path, err)
	}
	license, err := query(ctx, path, "-hide_banner", "-L")
	if err != nil {
		return Binary{}, err
	}
	if strings.TrimSpace(string(license)) == "" {
		return Binary{}, fmt.Errorf("%s at %q returned an empty license response", name, path)
	}
	return Binary{Path: path, Version: version, Configuration: configuration, License: strings.TrimSpace(string(license))}, nil
}
