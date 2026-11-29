package probe

import (
	"bufio"
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	initialKeyframeWindow = 20 // seconds of initial video packets to inspect
	initialKeyframeLimit  = 5  // 4 intervals is enough to classify long-GOP media
)

// InitialKeyframeInterval inspects up to the first 20 seconds of video packets
// and returns the largest interval between initial keyframes (or the observed
// span from the first keyframe when only one keyframe appears in the window).
// It runs without decoding frames and stops early once enough keyframes are seen.
func InitialKeyframeInterval(parent context.Context, executable, path string) (time.Duration, error) {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(path) {
		return 0, errors.New("keyframe inspection requires absolute tool and media paths")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	args := []string{
		"-v", "error",
		"-protocol_whitelist", "file",
		"-nofind_stream_info",
		"-select_streams", "v:0",
		"-read_intervals", "%+" + strconv.Itoa(initialKeyframeWindow),
		"-show_packets",
		"-show_entries", "packet=pts_time,flags",
		"-of", "compact=p=0",
		"-i", path,
	}
	command := exec.CommandContext(ctx, executable, args...)
	command.WaitDelay = time.Second
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			command.Env = append(command.Env, variable)
		}
	}
	configureCommand(command)
	pipe, err := command.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := command.Start(); err != nil {
		_ = pipe.Close()
		return 0, err
	}

	var keyframes []time.Duration
	var maxPTS time.Duration
	hasMaxPTS := false
	earlyStop := false

	scanner := bufio.NewScanner(pipe)
	for scanner.Scan() {
		pts, isKey, ok := parseKeyframePacketLine(scanner.Text())
		if !ok {
			continue
		}
		if !hasMaxPTS || pts > maxPTS {
			maxPTS = pts
			hasMaxPTS = true
		}
		if isKey {
			keyframes = append(keyframes, pts)
			if len(keyframes) >= initialKeyframeLimit {
				earlyStop = true
				cancel()
				break
			}
		}
	}
	scanErr := scanner.Err()
	waitErr := command.Wait()
	if parent.Err() != nil {
		return 0, parent.Err()
	}
	if !earlyStop {
		if scanErr != nil {
			return 0, scanErr
		}
		if waitErr != nil {
			return 0, waitErr
		}
	}
	return maxKeyframeInterval(keyframes, maxPTS, hasMaxPTS), nil
}

func parseKeyframePacketLine(line string) (pts time.Duration, isKey, ok bool) {
	var ptsRaw, flags string
	for part := range strings.SplitSeq(line, "|") {
		name, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		switch name {
		case "pts_time":
			ptsRaw = value
		case "flags":
			flags = value
		}
	}
	if ptsRaw == "" || ptsRaw == "N/A" || strings.Contains(flags, "D") {
		return 0, false, false
	}
	seconds, err := strconv.ParseFloat(ptsRaw, 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, false, false
	}
	return time.Duration(math.Round(seconds * float64(time.Second))), strings.Contains(flags, "K"), true
}

func maxKeyframeInterval(keyframes []time.Duration, maxPTS time.Duration, hasMaxPTS bool) time.Duration {
	if len(keyframes) == 0 {
		return 0
	}
	slices.Sort(keyframes)
	if len(keyframes) == 1 {
		if hasMaxPTS && maxPTS > keyframes[0] {
			return maxPTS - keyframes[0]
		}
		return 0
	}
	var widest time.Duration
	for i := 1; i < len(keyframes); i++ {
		if gap := keyframes[i] - keyframes[i-1]; gap > widest {
			widest = gap
		}
	}
	return widest
}
