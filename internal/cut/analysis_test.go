package cut

import (
	"testing"
	"time"

	"video-editor/internal/domain"
	"video-editor/internal/probe"
)

func testRequest(start, end time.Duration) Request {
	return Request{VideoStream: 0, Ranges: []domain.TimeRange{{Start: stamp(start), End: stamp(end)}}, Settings: domain.ExportSettings{Mode: domain.StreamCopy, Container: domain.MP4}}
}

func testMetadata() probe.Metadata {
	duration := time.Second
	base := domain.Rational{Numerator: 1, Denominator: 1000}
	return probe.Metadata{Duration: &duration, Streams: []probe.Stream{{Index: 0, Type: "video", Codec: "h264", TimeBase: &base, Video: &probe.Video{NALLengthSize: 4}}, {Index: 1, Type: "audio", Codec: "aac", TimeBase: &base, Audio: &probe.Audio{}}, {Index: 2, Type: "audio", Codec: "aac", TimeBase: &base, Audio: &probe.Audio{}}}}
}

func addPacket(t *testing.T, i *inspection, stream int, pts, dts, duration int64, flags string) {
	t.Helper()
	if err := i.packet(probe.Packet{Stream: stream, PTS: &pts, DTS: &dts, Duration: &duration, Flags: flags}); err != nil {
		t.Fatal(err)
	}
}

func videoGroup(t *testing.T, i *inspection) {
	t.Helper()
	// Presentation reordering is normal; only decode timestamps must increase.
	for n, pts := range []int64{0, 100, 50, 150, 200, 300, 250, 350} {
		flag := "___"
		if n == 0 || n == 4 {
			flag = "K__"
		}
		addPacket(t, i, 0, pts, int64(n)*50-100, 50, flag)
	}
}

func TestBoundaryGuidanceAndPacketReordering(t *testing.T) {
	for _, tc := range []struct {
		start, end time.Duration
		want       Verdict
	}{{0, 200 * time.Millisecond, Candidate}, {25 * time.Millisecond, 200 * time.Millisecond, Adjustment}, {0, 175 * time.Millisecond, Adjustment}, {200 * time.Millisecond, 400 * time.Millisecond, Candidate}} {
		r := testRequest(tc.start, tc.end)
		i, err := newInspection(r, testMetadata())
		if err != nil {
			t.Fatal(err)
		}
		videoGroup(t, i)
		report := i.report(r, func(k accessPoint) bool { return !k.leading })
		if report.Verdict != tc.want {
			t.Fatalf("%v–%v: %+v", tc.start, tc.end, report)
		}
		if tc.start == 25*time.Millisecond {
			b := report.Ranges[0].In
			if b.Previous == nil || *b.Previous != 0 || b.Next == nil || *b.Next != 200*time.Millisecond || b.Requested != tc.start {
				t.Fatalf("wrong alternatives: %+v", b)
			}
		}
	}
}

func TestKeyframeFlagAloneAndLeadingPicturesAreInconclusive(t *testing.T) {
	r := testRequest(200*time.Millisecond, 400*time.Millisecond)
	i, _ := newInspection(r, testMetadata())
	videoGroup(t, i)
	if got := i.report(r, func(accessPoint) bool { return false }); got.Verdict != Unknown {
		t.Fatalf("flag alone accepted: %+v", got)
	}
	addPacket(t, i, 0, 175, 400, 25, "___")
	if got := i.report(r, func(k accessPoint) bool { return !k.leading }); got.Verdict != Unknown {
		t.Fatalf("leading picture accepted: %+v", got)
	}
}

func TestEverySelectedAudioStreamMustAlign(t *testing.T) {
	r := testRequest(0, 200*time.Millisecond)
	r.AudioStreams = []int{1, 2}
	i, _ := newInspection(r, testMetadata())
	videoGroup(t, i)
	addPacket(t, i, 1, 0, 0, 200, "K__")
	addPacket(t, i, 2, 0, 0, 128, "K__")
	addPacket(t, i, 2, 128, 128, 128, "K__")
	report := i.report(r, func(accessPoint) bool { return true })
	if report.Verdict != Adjustment || len(report.Ranges[0].Reasons) != 1 {
		t.Fatalf("audio bounds were hidden: %+v", report)
	}
	r.AudioStreams = []int{1}
	i, _ = newInspection(r, testMetadata())
	videoGroup(t, i)
	addPacket(t, i, 1, 0, 0, 200, "K__")
	if got := i.report(r, func(accessPoint) bool { return true }); got.Verdict != Candidate {
		t.Fatalf("explicit audio mapping ignored: %+v", got)
	}
}

func TestInvalidTimingDoesNotBecomeEligible(t *testing.T) {
	r := testRequest(0, 200*time.Millisecond)
	i, _ := newInspection(r, testMetadata())
	videoGroup(t, i)
	if err := i.packet(probe.Packet{Stream: 0}); err != nil {
		t.Fatal(err)
	}
	if got := i.report(r, func(accessPoint) bool { return true }); got.Verdict != Unknown {
		t.Fatalf("missing timing accepted: %+v", got)
	}
}

func TestRangeOrderValidationAndLimits(t *testing.T) {
	whole := testRequest(0, time.Second)
	whole.WholeSource = true
	if _, err := newInspection(whole, testMetadata()); err == nil {
		t.Fatal("whole-source scope accepted explicit cut ranges")
	}
	whole.Ranges = nil
	if _, err := newInspection(whole, testMetadata()); err != nil {
		t.Fatal(err)
	}
	r := testRequest(200*time.Millisecond, 400*time.Millisecond)
	r.Ranges = append(r.Ranges, testRequest(0, 200*time.Millisecond).Ranges...)
	i, err := newInspection(r, testMetadata())
	if err != nil {
		t.Fatal(err)
	}
	videoGroup(t, i)
	if got := i.report(r, func(accessPoint) bool { return true }); got.Ranges[0].In.Requested != 200*time.Millisecond || got.Ranges[1].In.Requested != 0 {
		t.Fatal("output order was sorted")
	}
	r.Ranges[1].End = stamp(250 * time.Millisecond)
	if _, err := newInspection(r, testMetadata()); err == nil {
		t.Fatal("overlap accepted")
	}
	r = testRequest(0, time.Second)
	r.AudioStreams = []int{1, 1}
	if _, err := newInspection(r, testMetadata()); err == nil {
		t.Fatal("duplicate stream accepted")
	}
	r = testRequest(0, time.Second)
	r.Ranges = make([]domain.TimeRange, 65)
	if _, err := newInspection(r, testMetadata()); err == nil {
		t.Fatal("unbounded range count")
	}
}

func TestRangeDurationUsesStreamTicks(t *testing.T) {
	m := testMetadata()
	decimal := 58633333 * time.Microsecond
	m.Duration = &decimal
	start, ticks := int64(0), int64(900608)
	m.Streams[0].StartPTS, m.Streams[0].DurationTS = &start, &ticks
	m.Streams[0].TimeBase = &domain.Rational{Numerator: 1, Denominator: 15360}
	end := 58633333333 * time.Nanosecond
	if _, err := newInspection(testRequest(50*time.Second, end), m); err != nil {
		t.Fatalf("exact source end rejected after decimal rounding: %v", err)
	}
	if _, err := newInspection(testRequest(50*time.Second, end+time.Nanosecond), m); err == nil {
		t.Fatal("range beyond exact source end accepted")
	}
	origin := 2 * time.Second
	m.StartTime, start = &origin, 30720
	if _, err := newInspection(testRequest(50*time.Second, end), m); err != nil {
		t.Fatalf("stream duration ignored source origin: %v", err)
	}
}

func TestSourceOriginAndRationalTimestamps(t *testing.T) {
	r := testRequest(0, 200*time.Millisecond)
	m := testMetadata()
	origin := 3 * time.Second
	m.StartTime = &origin
	i, _ := newInspection(r, m)
	addPacket(t, i, 0, 3000, 2900, 100, "K__")
	addPacket(t, i, 0, 3100, 3000, 100, "___")
	addPacket(t, i, 0, 3200, 3100, 100, "K__")
	if got := i.report(r, func(accessPoint) bool { return true }); got.Verdict != Candidate {
		t.Fatalf("source origin ignored: %+v", got)
	}
	for _, ticks := range []int64{-1, 1, 30000} {
		got, err := timestampDuration(domain.Timestamp{Ticks: ticks, TimeBase: domain.Rational{Numerator: 1001, Denominator: 30000}})
		if err != nil || got != time.Duration(float64(ticks)*1001/30000*1e9+float64(sign(ticks))*0.5) {
			t.Fatalf("rational conversion %d: %v %v", ticks, got, err)
		}
	}
}

func sign(x int64) int {
	if x < 0 {
		return -1
	}
	return 1
}

func TestConservativeCodecAccess(t *testing.T) {
	for _, tc := range []struct {
		name, codec string
		width       int
		data        []byte
		want        bool
	}{
		{"IDR", "h264", 4, []byte{0, 0, 0, 2, 0x65, 0x80}, true},
		{"non-IDR intra/recovery", "h264", 4, []byte{0, 0, 0, 2, 0x61, 0x80}, false},
		{"unknown length", "h264", 0, []byte{0, 0, 0, 2, 0x65, 0x80}, false},
		{"truncated", "h264", 4, []byte{0, 0, 0, 3, 0x65}, false},
		{"shown AV1 key", "av1", 0, []byte{0x0a, 1, 0, 0x32, 1, 0x10}, true},
		{"AV1 existing reference", "av1", 0, []byte{0x0a, 1, 0, 0x32, 1, 0x80}, false},
		{"AV1 intra only", "av1", 0, []byte{0x0a, 1, 0, 0x32, 1, 0x50}, false},
		{"AV1 no sequence", "av1", 0, []byte{0x32, 1, 0x10}, false},
		{"AV1 layered", "av1", 0, []byte{0x0e, 0, 1, 0, 0x32, 1, 0x10}, false},
		{"HEVC not proven", "hevc", 0, []byte{0x28, 1, 0x80}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := independentPacket(tc.codec, tc.width, tc.data); got != tc.want {
				t.Fatalf("got %t want %t", got, tc.want)
			}
		})
	}
}
