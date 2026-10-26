package ffmpeg

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestLogTailRetainsRecentBytes(t *testing.T) {
	log := newLogTail()
	want := ""
	random := rand.New(rand.NewPCG(1, 2))
	for iteration := 0; iteration < 100; iteration++ {
		chunk := strings.Repeat(string(rune('a'+iteration%26)), random.IntN(logLimit*2+1))
		count, err := log.Write([]byte(chunk))
		if err != nil || count != len(chunk) {
			t.Fatalf("write = %d, %v", count, err)
		}
		want += chunk
		if len(want) > logLimit {
			want = want[len(want)-logLimit:]
		}
		if got := log.text(); got != want || len(log.data) != logLimit {
			t.Fatalf("incorrect tail after iteration %d: got %d bytes, want %d", iteration, len(got), len(want))
		}
	}
	if !log.truncated {
		t.Fatal("missing truncation indication")
	}
}

func TestLogTailEmptyAndExactLimit(t *testing.T) {
	log := newLogTail()
	log.Write(nil)
	if log.text() != "" || log.truncated {
		t.Fatal("empty log changed state")
	}
	want := strings.Repeat("x", logLimit)
	log.Write([]byte(want))
	if log.text() != want || log.truncated {
		t.Fatal("an exact-limit log was truncated")
	}
	log.Write([]byte("last"))
	if len(log.text()) != logLimit || !strings.HasSuffix(log.text(), "last") || !log.truncated {
		t.Fatal("tail did not advance")
	}
}
