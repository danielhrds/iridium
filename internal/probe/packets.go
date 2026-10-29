package probe

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Packet struct {
	Stream   int              `json:"stream_index"`
	PTS      *int64           `json:"pts"`
	DTS      *int64           `json:"dts"`
	Duration *int64           `json:"duration"`
	Size     *int64           `json:"size,string"`
	Flags    string           `json:"flags"`
	Data     string           `json:"data"`
	Hash     string           `json:"data_hash"`
	SideData []PacketSideData `json:"side_data_list"`
}

type PacketSideData struct {
	Type           string `json:"side_data_type"`
	SkipSamples    int64  `json:"skip_samples"`
	DiscardPadding int64  `json:"discard_padding"`
}

// ScanPackets streams packet timing without decoding or retaining media payloads.
func ScanPackets(ctx context.Context, executable, path string, visit func(Packet) error) error {
	return scanPackets(ctx, executable, path, false, false, visit)
}

func ScanPacketHashes(ctx context.Context, executable, path string, visit func(Packet) error) error {
	return scanPackets(ctx, executable, path, true, false, visit)
}

func ScanAudioPacketHashes(ctx context.Context, executable, path string, visit func(Packet) error) error {
	return scanPackets(ctx, executable, path, true, true, visit)
}

func scanPackets(ctx context.Context, executable, path string, hashes, audioOnly bool, visit func(Packet) error) error {
	var options []string
	if hashes {
		options = []string{"-show_data_hash", "sha256"}
	}
	if audioOnly {
		options = append(options, "-select_streams", "a")
	}
	return packetQuery(ctx, executable, path, options, func(reader io.Reader) error {
		decoder := json.NewDecoder(reader)
		if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
			return errors.New("invalid packet document")
		}
		if token, err := decoder.Token(); err != nil || token != "packets" {
			return errors.New("missing packet list")
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
			return errors.New("invalid packet list")
		}
		count := 0
		for decoder.More() {
			count++
			if count > 2_000_000 {
				return errors.New("analysis exceeds the 2,000,000-packet limit")
			}
			var packet Packet
			if err := decoder.Decode(&packet); err != nil {
				return err
			}
			if err := visit(packet); err != nil {
				return err
			}
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
			return errors.New("incomplete packet list")
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
			return errors.New("incomplete packet document")
		}
		if _, err := decoder.Token(); err != io.EOF {
			return errors.New("unexpected trailing packet output")
		}
		return nil
	})
}

// PacketData checks the returned timestamp: ffprobe's interval seek is approximate.
func PacketData(ctx context.Context, executable, path string, stream int, absolute time.Duration) (Packet, []byte, error) {
	var document struct {
		Packets []Packet `json:"packets"`
	}
	options := []string{"-select_streams", fmt.Sprint(stream), "-read_intervals", fmt.Sprintf("%.9f%%+#1", absolute.Seconds()+0.000001), "-show_data"}
	err := packetQuery(ctx, executable, path, options, func(reader io.Reader) error {
		return json.NewDecoder(reader).Decode(&document)
	})
	if err != nil {
		return Packet{}, nil, err
	}
	if len(document.Packets) != 1 {
		return Packet{}, nil, errors.New("could not inspect the requested access packet")
	}
	packet := document.Packets[0]
	var data []byte
	for _, line := range strings.Split(packet.Data, "\n") {
		_, rest, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		hexadecimal, _, _ := strings.Cut(rest, "  ")
		decoded, err := hex.DecodeString(strings.ReplaceAll(hexadecimal, " ", ""))
		if err != nil {
			return Packet{}, nil, errors.New("invalid packet hex dump")
		}
		data = append(data, decoded...)
	}
	if len(data) == 0 {
		return Packet{}, nil, errors.New("access packet has no payload")
	}
	packet.Data = ""
	return packet, data, nil
}

func packetQuery(parent context.Context, executable, path string, options []string, read func(io.Reader) error) error {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(path) {
		return errors.New("packet inspection requires absolute tool and media paths")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	entries := "packet=stream_index,pts,dts,duration,size,flags"
	data := false
	for _, option := range options {
		if option == "-show_data" {
			data = true
		}
	}
	if data {
		entries += ",data"
	} else if len(options) != 0 {
		entries += ",data_hash"
	}
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-show_entries", entries + ":packet_side_data=side_data_type,skip_samples,discard_padding"}
	args = append(args, options...)
	args = append(args, "-of", "json", "-i", path)
	command := exec.CommandContext(ctx, executable, args...)
	command.WaitDelay = time.Second
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.EqualFold(name, "FFREPORT") {
			command.Env = append(command.Env, variable)
		}
	}
	log := boundedOutput{limit: logLimit}
	command.Stderr = &log
	configureCommand(command)
	pipe, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err = command.Start(); err != nil {
		_ = pipe.Close()
		return err
	}
	limit := int64(256 << 20)
	if data {
		limit = 16 << 20
	}
	reader := &io.LimitedReader{R: pipe, N: limit + 1}
	readErr := read(reader)
	if readErr != nil || reader.N == 0 {
		cancel()
	}
	waitErr := command.Wait()
	if parent.Err() != nil {
		return parent.Err()
	}
	if reader.N == 0 {
		return errors.New("packet inspection output limit exceeded")
	}
	if waitErr != nil && readErr == nil {
		return fmt.Errorf("ffprobe packet inspection: %w; %s", waitErr, strings.TrimSpace(log.buffer.String()))
	}
	if readErr != nil {
		return fmt.Errorf("read packet inspection: %w; %s", readErr, strings.TrimSpace(log.buffer.String()))
	}
	return nil
}
