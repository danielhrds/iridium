package cut

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

const packetRecordSize = 5*8 + sha256.Size

type packetRecord struct {
	pts, dts, duration int64
	skip, discard      int64
	hash               [sha256.Size]byte
}

type packetSpan struct {
	offset, count int64
	maxPTS        int64
	digest        hash.Hash
}

type packetReferences struct {
	files   []*os.File
	spans   [][]packetSpan
	cursors []packetCursor
}

type packetCursor struct {
	reader *bufio.Reader
	next   int64
	last   packetRecord
}

func buildPacketReferences(ctx context.Context, executable, directory string, plans []*TrimPlan) (references *packetReferences, err error) {
	r := &packetReferences{spans: make([][]packetSpan, len(plans))}
	var writers []*bufio.Writer
	defer func() {
		if err != nil {
			err = errors.Join(err, r.Close())
		}
	}()
	for stream := range plans[0].streams {
		file, openErr := os.OpenFile(filepath.Join(directory, fmt.Sprintf("source-packets-%d.bin", stream)), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if openErr != nil {
			return nil, openErr
		}
		r.files = append(r.files, file)
		writers = append(writers, bufio.NewWriterSize(file, 32*1024))
		r.cursors = append(r.cursors, packetCursor{reader: bufio.NewReaderSize(file, 32*1024), next: -1})
	}
	for part := range plans {
		r.spans[part] = make([]packetSpan, len(r.files))
		for stream := range r.files {
			r.spans[part][stream].digest = sha256.New()
		}
	}
	slots := make(map[int]int, len(r.files))
	for slot, stream := range plans[0].streams {
		slots[stream.metadata.Index] = slot
	}
	positions := make([]int64, len(r.files))
	err = probe.ScanPacketHashes(ctx, executable, plans[0].request.Path, func(packet probe.Packet) error {
		slot, selected := slots[packet.Stream]
		if !selected {
			return nil
		}
		stream := plans[0].streams[slot].metadata
		start, end, e := sourcePacketBounds(packet, *stream.TimeBase, plans[0].origin)
		if e != nil {
			return e
		}
		data, e := packetFingerprint(packet)
		if e != nil {
			return e
		}
		needed := false
		for part, plan := range plans {
			if !plan.selectsPacket(stream.Audio != nil, start, end) {
				continue
			}
			span := &r.spans[part][slot]
			if span.count == 0 {
				span.offset, span.maxPTS = positions[slot], *packet.PTS
			}
			if span.offset+span.count != positions[slot] {
				return errors.New("selected source packets are not contiguous in decode order")
			}
			span.count++
			span.maxPTS = max(span.maxPTS, *packet.PTS)
			_, _ = span.digest.Write(data[:])
			needed = true
		}
		if !needed {
			return nil
		}
		if _, e := writers[slot].Write(data[:]); e != nil {
			return e
		}
		positions[slot]++
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, writer := range writers {
		if err := writer.Flush(); err != nil {
			return nil, err
		}
	}
	for part, plan := range plans {
		for slot, expected := range plan.streams {
			span := &r.spans[part][slot]
			if span.count != int64(expected.count) || !slices.Equal(span.digest.Sum(nil), expected.digest.Sum(nil)) {
				return nil, errors.New("source packets changed since planning")
			}
			span.digest = nil
		}
	}
	return r, nil
}

func sourcePacketBounds(packet probe.Packet, base domain.Rational, origin time.Duration) (time.Duration, time.Duration, error) {
	if packet.PTS == nil || packet.DTS == nil || packet.Duration == nil || *packet.Duration <= 0 || *packet.PTS > math.MaxInt64-*packet.Duration || *packet.DTS > math.MaxInt64-*packet.Duration {
		return 0, 0, errors.New("source packet has unusable timing")
	}
	start, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS, TimeBase: base})
	if err != nil {
		return 0, 0, err
	}
	end, err := timestampDuration(domain.Timestamp{Ticks: *packet.PTS + *packet.Duration, TimeBase: base})
	if err != nil {
		return 0, 0, err
	}
	if origin > 0 && start < time.Duration(math.MinInt64)+origin || origin < 0 && end > time.Duration(math.MaxInt64)+origin {
		return 0, 0, domain.ErrTimeOverflow
	}
	return start - origin, end - origin, nil
}

func (r *packetReferences) Close() error {
	var err error
	for _, file := range r.files {
		err = errors.Join(err, file.Close())
	}
	r.files = nil
	return err
}

func (r *packetReferences) packet(part, stream, index int) (packetRecord, error) {
	span := r.spans[part][stream]
	if index < 0 || int64(index) >= span.count {
		return packetRecord{}, errors.New("output contains unexpected packets")
	}
	var data [packetRecordSize]byte
	position := span.offset + int64(index)
	cursor := &r.cursors[stream]
	if cursor.next > 0 && position == cursor.next-1 {
		return cursor.last, nil
	}
	if position != cursor.next {
		if _, err := r.files[stream].Seek(position*packetRecordSize, io.SeekStart); err != nil {
			return packetRecord{}, err
		}
		cursor.reader.Reset(r.files[stream])
	}
	if _, err := io.ReadFull(cursor.reader, data[:]); err != nil {
		return packetRecord{}, err
	}
	cursor.next = position + 1
	packet := packetRecord{pts: int64(binary.LittleEndian.Uint64(data[0:8])), dts: int64(binary.LittleEndian.Uint64(data[8:16])), duration: int64(binary.LittleEndian.Uint64(data[16:24]))}
	packet.skip = int64(binary.LittleEndian.Uint64(data[24:32]))
	packet.discard = int64(binary.LittleEndian.Uint64(data[32:40]))
	copy(packet.hash[:], data[40:])
	cursor.last = packet
	return packet, nil
}

func packetFingerprint(packet probe.Packet) ([packetRecordSize]byte, error) {
	var data [packetRecordSize]byte
	if packet.PTS == nil || packet.DTS == nil || packet.Duration == nil {
		return data, errors.New("packet reference is missing timing")
	}
	digest, err := decodePacketHash(packet.Hash)
	if err != nil {
		return data, err
	}
	binary.LittleEndian.PutUint64(data[0:8], uint64(*packet.PTS))
	binary.LittleEndian.PutUint64(data[8:16], uint64(*packet.DTS))
	binary.LittleEndian.PutUint64(data[16:24], uint64(*packet.Duration))
	skip, discard, err := packetAudioDiscard(packet)
	if err != nil {
		return data, err
	}
	binary.LittleEndian.PutUint64(data[24:32], uint64(skip))
	binary.LittleEndian.PutUint64(data[32:40], uint64(discard))
	copy(data[40:], digest[:])
	return data, nil
}

func packetAudioDiscard(packet probe.Packet) (int64, int64, error) {
	var skip, discard int64
	seen := false
	for _, side := range packet.SideData {
		if side.Type != "Skip Samples" {
			continue
		}
		if seen || side.SkipSamples < 0 || side.DiscardPadding < 0 {
			return 0, 0, errors.New("packet has invalid audio discard metadata")
		}
		skip, discard, seen = side.SkipSamples, side.DiscardPadding, true
	}
	return skip, discard, nil
}

func decodePacketHash(value string) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	if len(value) != len("SHA256:")+sha256.Size*2 || !strings.HasPrefix(value, "SHA256:") {
		return digest, errors.New("packet has invalid SHA256")
	}
	_, err := hex.Decode(digest[:], []byte(value[len("SHA256:"):]))
	return digest, err
}

func packetSelected(audio bool, start, end, in, out time.Duration) bool {
	if audio {
		return end > in && start < out
	}
	return start >= in && end <= out
}
