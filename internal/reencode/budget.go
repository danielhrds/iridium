package reencode

import (
	"errors"
	"fmt"
	"math/big"

	"video-editor/internal/domain"
)

const (
	containerHeaderReserveBytes = 64_000
	containerReservePercent     = 1
	pcm16BytesPerSample         = 2
	bytesPerKilobit             = 1_000 / 8
)

type BitrateBudget struct {
	MaxBytes, OverheadBytes, AudioBytes, VideoBytes int64
	VideoKbps                                       int
	VideoDuration, AudioDuration                    domain.Timestamp
}

func (p *ExportPlan) SizeBudget(maxBytes int64) (BitrateBudget, error) {
	if p == nil {
		return BitrateBudget{}, errors.New("prepare software export before calculating a size budget")
	}
	videoDuration := p.plan.TargetDuration()
	if p.plan.cadence != nil {
		videoDuration = p.plan.cadence.Duration()
	}
	return p.sizeBudgetForVideoDuration(maxBytes, videoDuration)
}

func (p *ExportPlan) sizeBudgetForVideoDuration(maxBytes int64, videoDuration domain.Timestamp) (BitrateBudget, error) {
	if maxBytes <= 0 {
		return BitrateBudget{}, errors.New("maximum output size must be a positive byte count")
	}
	budget := BitrateBudget{MaxBytes: maxBytes, AudioDuration: p.plan.TargetDuration(), VideoDuration: videoDuration}
	videoSeconds, err := budgetDuration(budget.VideoDuration)
	if err != nil {
		return BitrateBudget{}, err
	}
	audioSeconds, err := budgetDuration(budget.AudioDuration)
	if err != nil {
		return BitrateBudget{}, err
	}
	budget.OverheadBytes = containerHeaderReserveBytes + containerPercentageReserve(maxBytes).Int64()
	if budget.OverheadBytes >= maxBytes {
		return BitrateBudget{}, fmt.Errorf("maximum size of %d bytes cannot cover the %d-byte container reserve; increase the size limit", maxBytes, budget.OverheadBytes)
	}
	remaining := maxBytes - budget.OverheadBytes
	for _, stream := range p.streams {
		if stream.Kind != "audio" {
			continue
		}
		bytes, err := p.audioBudgetBytes(audioSeconds, stream)
		if err != nil {
			return BitrateBudget{}, err
		}
		if bytes.Cmp(big.NewInt(remaining)) >= 0 {
			return BitrateBudget{}, errors.New("selected audio and container reserve leave no video budget; increase the size limit, shorten the edit or change audio settings")
		}
		budget.AudioBytes += bytes.Int64()
		remaining -= bytes.Int64()
	}
	budget.VideoBytes = remaining
	kilobits := new(big.Rat).SetFrac(big.NewInt(remaining), big.NewInt(bytesPerKilobit))
	kilobits.Quo(kilobits, videoSeconds)
	kbps := new(big.Int).Quo(kilobits.Num(), kilobits.Denom())
	if kbps.Cmp(big.NewInt(minVideoKbps)) < 0 {
		return BitrateBudget{}, fmt.Errorf("size budget leaves less than %d kbit/s for video; increase the size limit, shorten the edit or change audio settings", minVideoKbps)
	}
	budget.VideoKbps = maxVideoKbps
	if kbps.Cmp(big.NewInt(maxVideoKbps)) < 0 {
		budget.VideoKbps = int(kbps.Int64())
	}
	return budget, nil
}

func budgetDuration(duration domain.Timestamp) (*big.Rat, error) {
	if err := duration.Validate(); err != nil {
		return nil, fmt.Errorf("size budget duration: %w", err)
	}
	if duration.Ticks <= 0 {
		return nil, errors.New("size budget requires a positive edited duration")
	}
	seconds := new(big.Rat).SetFrac64(duration.TimeBase.Numerator, duration.TimeBase.Denominator)
	return seconds.Mul(seconds, new(big.Rat).SetInt64(duration.Ticks)), nil
}

func (p *ExportPlan) audioBudgetBytes(seconds *big.Rat, stream StreamMapping) (*big.Int, error) {
	switch p.profile.AudioEncoder {
	case "aac":
		bytes := new(big.Rat).Mul(seconds, big.NewRat(int64(p.profile.AudioKbps)*bytesPerKilobit, 1))
		return ceilBudgetValue(bytes), nil
	case "pcm_s16le":
		if stream.SampleRate <= 0 || stream.Channels <= 0 {
			return nil, fmt.Errorf("PCM size budget requires the sample rate and channels for audio #%d", stream.SourceIndex)
		}
		samples := new(big.Rat).Mul(seconds, new(big.Rat).SetInt64(stream.SampleRate))
		bytes := ceilBudgetValue(samples)
		bytes.Mul(bytes, big.NewInt(int64(stream.Channels)))
		return bytes.Mul(bytes, big.NewInt(pcm16BytesPerSample)), nil
	default:
		return nil, errors.New("size budgeting supports AAC or PCM 16-bit audio")
	}
}

func (budget BitrateBudget) retryVideoKbps(previousKbps int, actualBytes, videoBytes int64) (int, error) {
	if actualBytes <= budget.MaxBytes || videoBytes <= 0 || videoBytes > actualBytes {
		return 0, errors.New("cannot calculate a retry budget from incomplete output sizes")
	}
	reserve := containerPercentageReserve(budget.MaxBytes)
	reserve.Add(reserve, big.NewInt(actualBytes-videoBytes))
	initialReserve := big.NewInt(budget.MaxBytes - budget.VideoBytes)
	if reserve.Cmp(initialReserve) < 0 {
		reserve.Set(initialReserve)
	}
	available := new(big.Int).Sub(big.NewInt(budget.MaxBytes), reserve)
	if available.Sign() <= 0 {
		return 0, errors.New("audio and measured container overhead leave no video budget for a retry; increase the limit or change audio settings")
	}
	kbps := available.Mul(available, big.NewInt(int64(previousKbps)))
	kbps.Quo(kbps, big.NewInt(videoBytes))
	if kbps.Cmp(big.NewInt(minVideoKbps)) < 0 {
		return 0, errors.New("retry would require less than the minimum video bitrate; increase the limit, shorten the edit or change audio settings")
	}
	return int(kbps.Int64()), nil
}

func containerPercentageReserve(maxBytes int64) *big.Int {
	reserve := new(big.Rat).SetFrac(big.NewInt(maxBytes), big.NewInt(100))
	reserve.Mul(reserve, big.NewRat(containerReservePercent, 1))
	return ceilBudgetValue(reserve)
}

func ceilBudgetValue(value *big.Rat) *big.Int {
	whole, remainder := new(big.Int), new(big.Int)
	whole.QuoRem(value.Num(), value.Denom(), remainder)
	if remainder.Sign() > 0 {
		whole.Add(whole, big.NewInt(1))
	}
	return whole
}
