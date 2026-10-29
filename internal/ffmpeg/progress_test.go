package ffmpeg

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProgressAcrossWrites(t *testing.T) {
	var updates []Progress
	cancelled := false
	writer := progressWriter{publish: func(progress Progress) { updates = append(updates, progress) }, cancel: func() { cancelled = true }}
	chunks := []string{
		"fra", "me=2\r\nout_time_us=-250000\ntotal_size=N/A\nspeed= 1.25x\n",
		"new_field=value\nprogress=continue\nframe=4\nout_time_us=1250000\ntotal_size=42\nspeed=N/A\nprogress=en", "d\n",
	}
	for _, chunk := range chunks {
		if count, err := writer.Write([]byte(chunk)); err != nil || count != len(chunk) {
			t.Fatalf("write = %d, %v", count, err)
		}
	}
	if writer.err != nil || cancelled || len(writer.pending) != 0 || len(updates) != 2 {
		t.Fatalf("invalid progress handling: err=%v cancelled=%v updates=%d", writer.err, cancelled, len(updates))
	}
	first, last := updates[0], updates[1]
	if first.Frame == nil || *first.Frame != 2 || first.OutputTime == nil || *first.OutputTime != -250*time.Millisecond || first.Bytes != nil || first.Speed == nil || *first.Speed != 1.25 || first.Done {
		t.Fatalf("incorrect first snapshot: %#v", first)
	}
	if last.Frame == nil || *last.Frame != 4 || last.OutputTime == nil || *last.OutputTime != 1250*time.Millisecond || last.Bytes == nil || *last.Bytes != 42 || last.Speed != nil || !last.Done {
		t.Fatalf("incorrect final snapshot: %#v", last)
	}
	if *first.Frame != 2 {
		t.Fatal("later progress mutated an earlier snapshot")
	}
}

func TestProgressResetsAbsentFields(t *testing.T) {
	writer := progressWriter{publish: func(Progress) {}, cancel: func() {}}
	writer.Write([]byte("frame=10\nprogress=continue\nframe=N/A\nout_time_us=N/A\nprogress=end\n"))
	if writer.err != nil || writer.last.Frame != nil || writer.last.OutputTime != nil || !writer.last.Done {
		t.Fatalf("stale values survived a new snapshot: %#v, %v", writer.last, writer.err)
	}
}

func TestProgressMicrosecondRange(t *testing.T) {
	for _, test := range []struct {
		micros    int64
		available bool
	}{
		{math.MinInt64, false}, {math.MinInt64 + 1, false},
		{-9223372036854776, false}, {-9223372036854775, true}, {0, true},
		{9223372036854775, true}, {9223372036854776, false}, {math.MaxInt64, false},
	} {
		t.Run(strconv.FormatInt(test.micros, 10), func(t *testing.T) {
			var updates []Progress
			writer := progressWriter{publish: func(p Progress) { updates = append(updates, p) }, cancel: func() { t.Error("unrepresentable progress cancelled the process") }}
			writer.Write([]byte("out_time_us=" + strconv.FormatInt(test.micros, 10) + "\nprogress=continue\nout_time_us=1000000\nprogress=end\n"))
			if writer.err != nil || len(updates) != 2 {
				t.Fatalf("progress failed: %+v %v", updates, writer.err)
			}
			first, last := updates[0], updates[1]
			if (first.OutputTime != nil) != test.available {
				t.Fatalf("incorrect duration representation: %+v", first)
			}
			if test.available && *first.OutputTime != time.Duration(test.micros)*time.Microsecond {
				t.Fatal("progress time changed")
			}
			if last.OutputTime == nil || *last.OutputTime != time.Second || !last.Done {
				t.Fatalf("progress did not recover: %+v", last)
			}
		})
	}
}

func TestInvalidProgressCancels(t *testing.T) {
	for _, input := range []string{
		"not a record\n", "=value\n", "bad key=value\n", "frame=-1\n", "frame=oops\n",
		"total_size=-2\n", "out_time_us=9223372036854775808\n", "out_time_us=-9223372036854775809\n",
		"speed=NaNx\n", "speed=Infx\n", "speed=-1x\n", "progress=unknown\n",
		"progress=end\nframe=2\n", strings.Repeat("x", progressLineLimit+1),
	} {
		t.Run(input[:min(len(input), 40)], func(t *testing.T) {
			cancelled := false
			writer := progressWriter{publish: func(Progress) {}, cancel: func() { cancelled = true }}
			writer.Write([]byte(input))
			if !errors.Is(writer.err, ErrProgress) || !cancelled || len(writer.pending) > progressLineLimit {
				t.Fatalf("invalid progress was not bounded/cancelled: %v", writer.err)
			}
		})
	}
}

func TestProgressLineLimitAcrossWrites(t *testing.T) {
	cancelled := false
	writer := progressWriter{publish: func(Progress) {}, cancel: func() { cancelled = true }}
	writer.Write([]byte(strings.Repeat("x", progressLineLimit)))
	writer.Write([]byte("x\n"))
	if !cancelled || !errors.Is(writer.err, ErrProgress) {
		t.Fatal("fragmented oversized line escaped the limit")
	}
}
