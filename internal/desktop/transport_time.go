package desktop

import (
	"fmt"
	"time"
)

func timecode(value time.Duration, available bool) string {
	if !available || value < 0 {
		return "--:--:--.---"
	}
	milliseconds := value.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", milliseconds/3600000, milliseconds/60000%60, milliseconds/1000%60, milliseconds%1000)
}
