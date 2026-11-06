package cut

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/ffmpeg"
	"video-editor/internal/mediatools"
	"video-editor/internal/probe"
)

// Inspect performs a bounded preflight, not an export or a guarantee about
// decoded output. A later export must verify actual bounds, decoding and joins.
func Inspect(parent context.Context, tools mediatools.Paths, request Request) (Report, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	path, err := filepath.Abs(request.Path)
	if err != nil {
		return Report{}, err
	}
	before, err := os.Stat(path)
	if err != nil || !before.Mode().IsRegular() {
		return Report{}, fmt.Errorf("inspect local source: %w", errors.Join(err, errors.New("a regular file is required")))
	}
	// Discovery verifies the actual executables without installing dependencies.
	probeTool, err := mediatools.DiscoverFFprobe(ctx, tools.FFprobe)
	if err != nil {
		return Report{}, err
	}
	metadata, err := probe.Read(ctx, probeTool.Path, path)
	if err != nil {
		return Report{}, err
	}
	i, err := newInspection(request, metadata)
	if err != nil {
		return Report{Verdict: Blocked, Reasons: []string{err.Error()}}, nil
	}
	if err = probe.ScanPackets(ctx, probeTool.Path, path, i.packet); err != nil {
		return Report{}, err
	}
	verified := make(map[int64]bool)
	checked := make(map[int64]bool)
	verify := func(key accessPoint) bool {
		if checked[key.pts] {
			return verified[key.pts]
		}
		checked[key.pts] = true
		packet, data, err := probe.PacketData(ctx, probeTool.Path, path, request.VideoStream, key.at+i.origin)
		valid := err == nil && packet.PTS != nil && *packet.PTS == key.pts && strings.Contains(packet.Flags, "K") && !strings.ContainsAny(packet.Flags, "CD") && !key.leading
		verified[key.pts] = valid && independentPacket(i.video.stream.Codec, i.video.stream.Video.NALLengthSize, data)
		return verified[key.pts]
	}
	report := i.report(request, verify)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	// A zero-duration temporary mux checks selected headers against the installed
	// muxer. It copies no selected interval and never publishes a user output.
	if err := checkContainer(ctx, tools, path, request); err != nil {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		report.Verdict = Blocked
		report.Reasons = append(report.Reasons, "Container preflight failed: "+err.Error())
	} else {
		report.Reasons = append(report.Reasons, fmt.Sprintf("Initial %s compatibility check passed. Actual export still needs cut and playback validation.", strings.ToUpper(string(request.Settings.Container))))
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return Report{}, errors.New("source changed during analysis; analyze it again")
	}
	return report, nil
}

func (i *inspection) report(request Request, verify func(accessPoint) bool) Report {
	report := Report{Verdict: Candidate, Container: request.Settings.Container, Packets: i.packets}
	requests := i.requests
	if request.WholeSource {
		var end time.Duration
		for _, stream := range i.streams {
			end = max(end, stream.lastEnd)
		}
		requests = []time.Duration{0, end}
	}
	for n := 0; n < len(requests)/2; n++ {
		r := RangeResult{In: i.boundary(requests[2*n]), Out: i.boundary(requests[2*n+1]), Verdict: Candidate}
		for edge, b := range []*Boundary{&r.In, &r.Out} {
			if request.WholeSource {
				b.AccessVerified = len(i.video.keys) > 0
				if edge == 0 && b.AccessVerified {
					key := i.video.keys[0]
					b.AccessVerified = key.at == i.video.firstStart && verify(key)
				}
				b.PacketAligned = b.AccessVerified
				b.Description = "Original stream boundary; no cut is applied."
				if !b.PacketAligned {
					r.Verdict = worse(r.Verdict, Unknown)
				}
				continue
			}
			var exact *accessPoint
			for _, k := range i.video.keys {
				safe := func() bool { return verify(k) && (edge == 0 || k.previousClosed) }
				if b.Previous != nil && k.at == *b.Previous {
					b.PreviousVerified = safe()
				}
				if b.Next != nil && k.at == *b.Next {
					b.NextVerified = safe()
				}
				if k.at == b.Requested {
					copy := k
					exact = &copy
				}
			}
			if edge == 1 && b.Requested == i.video.lastEnd && len(i.video.keys) > 0 && i.video.groupMin >= i.video.keys[len(i.video.keys)-1].at {
				b.PacketAligned, b.AccessVerified = true, true
				b.Description = "End of the video packet stream."
			} else if exact != nil {
				b.AccessVerified = verify(*exact)
				b.PacketAligned = b.AccessVerified && (edge == 0 || exact.previousClosed)
				b.Description = "Keyframe found; safe decoding at this cut is unconfirmed."
				if b.PacketAligned {
					b.Description = "Video boundary verified."
				}
				if !b.PacketAligned {
					r.Verdict = worse(r.Verdict, Unknown)
				}
			} else {
				r.Verdict = worse(r.Verdict, Adjustment)
				b.Description = "Cut falls between keyframes. Nearby video boundaries are listed below."
			}
			for _, index := range request.AudioStreams {
				s := i.streams[index]
				if !s.edges[2*n+edge] || s.crossings[2*n+edge] {
					r.Verdict = worse(r.Verdict, Adjustment)
					r.Reasons = append(r.Reasons, fmt.Sprintf("Audio #%d has no exact packet boundary at %s; audio bounds also need adjustment or explicit re-encoding.", index, b.Requested))
				}
			}
		}
		for _, index := range append([]int{request.VideoStream}, request.AudioStreams...) {
			s := i.streams[index]
			if !s.seen || s.invalid {
				r.Verdict = worse(r.Verdict, Unknown)
				r.Reasons = append(r.Reasons, fmt.Sprintf("Stream #%d has missing, discarded/corrupt or non-monotonic packet timing; safe copying is not established.", s.stream.Index))
			}
		}
		report.Verdict = worse(report.Verdict, r.Verdict)
		report.Ranges = append(report.Ranges, r)
	}
	return report
}

func worse(a, b Verdict) Verdict {
	priority := map[Verdict]int{Candidate: 0, Adjustment: 1, Unknown: 2, Blocked: 3}
	if priority[b] > priority[a] {
		return b
	}
	return a
}

func checkContainer(ctx context.Context, tools mediatools.Paths, path string, request Request) error {
	binary, err := mediatools.DiscoverFFmpeg(ctx, tools.FFmpeg)
	if err != nil {
		return err
	}
	workspace, err := ffmpeg.NewWorkspaceContext(ctx, "")
	if err != nil {
		return err
	}
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-i", path, "-map", fmt.Sprintf("0:%d", request.VideoStream)}
	for _, stream := range request.AudioStreams {
		args = append(args, "-map", fmt.Sprintf("0:%d", stream))
	}
	format := "mp4"
	if request.Settings.Container == domain.MKV {
		format = "matroska"
	}
	args = append(args, "-t", "0", "-c", "copy", "-f", format, "-fs", "1048576")
	_, runErr := workspace.Run(ctx, ffmpeg.Request{Executable: binary.Path, Arguments: args, OutputName: "headers." + string(request.Settings.Container)})
	return errors.Join(runErr, workspace.Close())
}
