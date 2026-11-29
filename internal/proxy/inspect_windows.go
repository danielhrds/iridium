package proxy

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"math/big"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"video-editor/internal/probe"
)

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

type audioPacket struct {
	streamIndex int
	pts         int64
	dts         int64
	hasDTS      bool
	duration    int64
	hasDuration bool
	dataHash    string
}

func parseAudioPacket(line string) (audioPacket, bool, error) {
	data := fields(line)
	if data["stream_index"] == "" {
		return audioPacket{}, false, nil
	}
	if data["data_hash"] == "" || data["pts"] == "" {
		return audioPacket{}, false, errors.New("invalid audio packet")
	}
	index, err := strconv.Atoi(data["stream_index"])
	if err != nil {
		return audioPacket{}, false, errors.New("invalid audio packet stream index")
	}
	pts, err := strconv.ParseInt(data["pts"], 10, 64)
	if err != nil {
		return audioPacket{}, false, errors.New("invalid audio packet timestamp")
	}
	packet := audioPacket{streamIndex: index, pts: pts, dataHash: data["data_hash"]}
	if raw := data["dts"]; raw != "" && raw != "N/A" {
		dts, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return audioPacket{}, false, errors.New("invalid audio packet decode timestamp")
		}
		packet.dts, packet.hasDTS = dts, true
	}
	if raw := data["duration"]; raw != "" && raw != "N/A" {
		dur, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return audioPacket{}, false, errors.New("invalid audio packet duration")
		}
		packet.duration, packet.hasDuration = dur, true
	}
	return packet, true, nil
}

// audioTimestampMatches compares two packet timestamps expressed in their respective
// stream time bases. Identical time bases require exact tick equality; differing time
// bases (such as MKV 1/1000 remuxed into MP4 1/48000) allow up to one tick of the
// coarser time base: |a*(nA/dA) - b*(nB/dB)| <= max(nA/dA, nB/dB).
func audioTimestampMatches(a int64, tbA probe.Rational, b int64, tbB probe.Rational) bool {
	if tbA == tbB {
		return a == b
	}
	// Compare |a*nA*dB - b*nB*dA| <= max(nA*dB, nB*dA) exactly without float rounding.
	scaleA := new(big.Int).Mul(big.NewInt(tbA.Numerator), big.NewInt(tbB.Denominator))
	scaleB := new(big.Int).Mul(big.NewInt(tbB.Numerator), big.NewInt(tbA.Denominator))
	left := new(big.Int).Mul(big.NewInt(a), scaleA)
	right := new(big.Int).Mul(big.NewInt(b), scaleB)
	diff := new(big.Int).Abs(new(big.Int).Sub(left, right))
	tol := scaleA
	if scaleB.Cmp(tol) > 0 {
		tol = scaleB
	}
	return diff.Cmp(tol) <= 0
}

func startAudioPacketScan(ctx context.Context, tool, path string) (*exec.Cmd, *bufio.Scanner, error) {
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-of", "compact=p=0",
		"-select_streams", "a", "-show_packets", "-show_data_hash", "sha256",
		"-show_entries", "packet=stream_index,pts,dts,duration,data_hash", "-i", path}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return cmd, bufio.NewScanner(output), nil
}

func nextAudioPacket(scanner *bufio.Scanner) (audioPacket, bool, error) {
	for scanner.Scan() {
		packet, ok, err := parseAudioPacket(scanner.Text())
		if err != nil {
			return audioPacket{}, false, err
		}
		if ok {
			return packet, true, nil
		}
	}
	return audioPacket{}, false, scanner.Err()
}

func verifyAudioPackets(ctx context.Context, tool, sourcePath, proxyPath string, sourceTimeBases, proxyTimeBases map[int]probe.Rational) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srcCmd, srcScan, err := startAudioPacketScan(ctx, tool, sourcePath)
	if err != nil {
		return err
	}
	dstCmd, dstScan, err := startAudioPacketScan(ctx, tool, proxyPath)
	if err != nil {
		cancel()
		_ = srcCmd.Wait()
		return err
	}
	compareErr := compareAudioPackets(sourceTimeBases, proxyTimeBases,
		func() (audioPacket, bool, error) { return nextAudioPacket(srcScan) },
		func() (audioPacket, bool, error) { return nextAudioPacket(dstScan) })
	if compareErr != nil {
		cancel()
	}
	srcErr := srcCmd.Wait()
	dstErr := dstCmd.Wait()
	if compareErr != nil {
		return compareErr
	}
	return errors.Join(srcErr, dstErr)
}

func compareAudioPackets(sourceTimeBases, proxyTimeBases map[int]probe.Rational, nextSource, nextProxy func() (audioPacket, bool, error)) error {
	for {
		src, srcOK, err := nextSource()
		if err != nil {
			return err
		}
		dst, dstOK, err := nextProxy()
		if err != nil {
			return err
		}
		if !srcOK && !dstOK {
			return nil
		}
		if srcOK != dstOK || src.streamIndex != dst.streamIndex || src.dataHash != dst.dataHash {
			return errors.New("proxy audio packets or timestamps changed")
		}
		srcTB, okA := sourceTimeBases[src.streamIndex]
		dstTB, okB := proxyTimeBases[dst.streamIndex]
		if !okA || !okB || srcTB.Validate() != nil || dstTB.Validate() != nil {
			return errors.New("proxy audio stream time base missing or invalid")
		}
		if !audioTimestampMatches(src.pts, srcTB, dst.pts, dstTB) {
			return errors.New("proxy audio packets or timestamps changed")
		}
		if src.hasDTS && dst.hasDTS && !audioTimestampMatches(src.dts, srcTB, dst.dts, dstTB) {
			return errors.New("proxy audio packets or timestamps changed")
		}
		if src.hasDuration && dst.hasDuration && !audioTimestampMatches(src.pts+src.duration, srcTB, dst.pts+dst.duration, dstTB) {
			return errors.New("proxy audio packets or timestamps changed")
		}
	}
}
