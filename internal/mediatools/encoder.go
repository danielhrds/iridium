package mediatools

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

func EncoderSampleRates(ctx context.Context, executable, encoder string) ([]int64, error) {
	output, err := query(ctx, executable, "-hide_banner", "-h", "encoder="+encoder)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(output), "\n") {
		values, ok := strings.CutPrefix(strings.TrimSpace(line), "Supported sample rates:")
		if !ok {
			continue
		}
		var rates []int64
		for _, value := range strings.Fields(values) {
			rate, err := strconv.ParseInt(value, 10, 64)
			if err != nil || rate <= 0 {
				return nil, fmt.Errorf("invalid %s encoder sample rate %q", encoder, value)
			}
			rates = append(rates, rate)
		}
		if len(rates) > 0 {
			return rates, nil
		}
	}
	return nil, fmt.Errorf("encoder %s did not report supported sample rates", encoder)
}
