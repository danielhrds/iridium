package proxy

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"video-editor/internal/probe"
)

func sourceIdentity(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("proxy source must be a regular file")
	}
	var identity syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &identity); err != nil {
		return "", fmt.Errorf("identify proxy source: %w", err)
	}
	return fmt.Sprintf("%q|%08x:%08x%08x|%08x%08x|%08x%08x",
		filepath.Clean(path), identity.VolumeSerialNumber, identity.FileIndexHigh, identity.FileIndexLow,
		identity.FileSizeHigh, identity.FileSizeLow, identity.LastWriteTime.HighDateTime, identity.LastWriteTime.LowDateTime), nil
}

func inspectLines(ctx context.Context, tool, path string, args []string, visit func(string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args = append([]string{"-v", "error", "-protocol_whitelist", "file", "-of", "compact=p=0"}, args...)
	cmd := exec.CommandContext(ctx, tool, append(args, "-i", path)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		if err = visit(scanner.Text()); err != nil {
			break
		}
	}
	err = errors.Join(err, scanner.Err())
	if err != nil {
		cancel()
	}
	return errors.Join(err, cmd.Wait())
}

func fields(line string) map[string]string {
	record := make(map[string]string)
	for part := range strings.SplitSeq(line, "|") {
		name, value, ok := strings.Cut(part, "=")
		if ok {
			record[name] = value
		}
	}
	return record
}

type packetTimeline struct {
	Count  int
	Digest [sha256.Size]byte
}

func inspectVideoPackets(ctx context.Context, tool, path string, timeBase probe.Rational, gop int) (packetTimeline, error) {
	return videoPacketTimeline(timeBase, gop, func(visit func(string) error) error {
		return inspectLines(ctx, tool, path, []string{"-nofind_stream_info", "-select_streams", "v:0",
			"-show_packets", "-show_entries", "packet=pts,dts,flags"}, visit)
	})
}

func videoPacketTimeline(timeBase probe.Rational, gop int, scan func(func(string) error) error) (packetTimeline, error) {
	if err := timeBase.Validate(); err != nil {
		return packetTimeline{}, err
	}
	h := sha256.New()
	var timeline packetTimeline
	var last int64
	digest := func(tick int64) error {
		if timeline.Count != 0 && tick <= last {
			return errors.New("video packet timestamps repeat or exceed the reorder window")
		}
		last = tick
		var sample [8]byte
		binary.LittleEndian.PutUint64(sample[:], uint64(tick))
		h.Write(sample[:])
		timeline.Count++
		return nil
	}

	// Sources can have B-frames. Keep a bounded lookahead to hash their PTS in display order.
	// The proxy itself must already be in display order.
	const lookahead = 256
	var buffer [2 * lookahead]int64
	pending := buffer[:0]
	flush := func(count int) error {
		slices.Sort(pending)
		for _, tick := range pending[:count] {
			if err := digest(tick); err != nil {
				return err
			}
		}
		pending = pending[:copy(pending, pending[count:])]
		return nil
	}

	err := scan(func(line string) error {
		data := fields(line)
		flags, ok := data["flags"]
		if !ok {
			return nil
		}
		if strings.Contains(flags, "C") {
			return errors.New("corrupt video packet")
		}
		if strings.Contains(flags, "D") {
			if gop != 0 {
				return errors.New("proxy contains a video packet marked for discard")
			}
			return nil
		}
		pts, err := strconv.ParseInt(data["pts"], 10, 64)
		if err != nil || pts > math.MaxInt64/timeBase.Numerator || pts < math.MinInt64/timeBase.Numerator {
			return errors.New("invalid video packet timestamp")
		}
		tick := pts * timeBase.Numerator
		if gop != 0 {
			dts, err := strconv.ParseInt(data["dts"], 10, 64)
			if err != nil || dts != pts {
				return errors.New("proxy video packets are not in presentation order")
			}
			if strings.Contains(flags, "K") != (timeline.Count%gop == 0) {
				return errors.New("encoder did not honor the proxy keyframe interval")
			}
			return digest(tick)
		}
		pending = append(pending, tick)
		if len(pending) == len(buffer) {
			return flush(lookahead)
		}
		return nil
	})
	if err != nil {
		return packetTimeline{}, err
	}
	if err := flush(len(pending)); err != nil {
		return packetTimeline{}, err
	}
	if timeline.Count == 0 {
		return packetTimeline{}, errors.New("no video packets with presentation timestamps")
	}
	h.Sum(timeline.Digest[:0])
	return timeline, nil
}

func audioDigest(ctx context.Context, tool, path string) (string, error) {
	h := sha256.New()
	err := inspectLines(ctx, tool, path, []string{"-select_streams", "a", "-show_packets", "-show_data_hash", "sha256", "-show_entries", "packet=stream_index,pts,dts,duration,data_hash"}, func(line string) error {
		data := fields(line)
		if data["stream_index"] == "" {
			return nil
		}
		if data["data_hash"] == "" || data["pts"] == "" {
			return errors.New("invalid audio packet")
		}
		fmt.Fprintln(h, data["stream_index"], data["pts"], data["dts"], data["duration"], data["data_hash"])
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}
