package desktop

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func timecode(value time.Duration, available bool) string {
	if !available || value < 0 {
		return "--:--:--.---"
	}
	milliseconds := value.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", milliseconds/3600000, milliseconds/60000%60, milliseconds/1000%60, milliseconds%1000)
}

func boundaryTimecode(value time.Duration) string {
	if value < 0 || value%time.Millisecond == 0 {
		return timecode(value, true)
	}
	seconds := value / time.Second
	fraction := strings.TrimRight(fmt.Sprintf("%09d", value%time.Second), "0")
	return fmt.Sprintf("%02d:%02d:%02d.%s", seconds/3600, seconds/60%60, seconds%60, fraction)
}

func parseTimecode(text string) (time.Duration, error) {
	invalid := errors.New("Use HH:MM:SS with 3 to 9 decimal digits.")
	parts := strings.Split(strings.TrimSpace(text), ":")
	if len(parts) != 3 || len(parts[0]) < 2 || len(parts[1]) != 2 {
		return 0, invalid
	}
	seconds := strings.Split(parts[2], ".")
	if len(seconds) != 2 || len(seconds[0]) != 2 || len(seconds[1]) < 3 || len(seconds[1]) > 9 {
		return 0, invalid
	}
	var values [4]uint64
	for i, part := range []string{parts[0], parts[1], seconds[0], seconds[1]} {
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return 0, invalid
			}
		}
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return 0, invalid
		}
		values[i] = value
	}
	if values[0] > uint64(math.MaxInt64/int64(time.Hour)) || values[1] >= 60 || values[2] >= 60 {
		return 0, invalid
	}
	whole := values[0]*3600 + values[1]*60 + values[2]
	if whole > uint64(math.MaxInt64/int64(time.Second)) {
		return 0, invalid
	}
	nanoseconds := whole * uint64(time.Second)
	fraction := values[3]
	for digits := len(seconds[1]); digits < 9; digits++ {
		fraction *= 10
	}
	if fraction > uint64(math.MaxInt64)-nanoseconds {
		return 0, invalid
	}
	return time.Duration(nanoseconds + fraction), nil
}
