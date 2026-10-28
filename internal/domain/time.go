package domain

import (
	"errors"
	"fmt"
	"math/big"
)

var ErrTimeOverflow = errors.New("time result exceeds int64 representation")

type Rational struct {
	Numerator   int64 `json:"numerator"`
	Denominator int64 `json:"denominator"`
}

func (value Rational) Validate() error {
	if value.Numerator <= 0 || value.Denominator <= 0 {
		return errors.New("rational numerator and denominator must be positive")
	}

	return nil
}

type Timestamp struct {
	Ticks    int64    `json:"ticks"`
	TimeBase Rational `json:"time_base"`
}

func (value Timestamp) Validate() error {
	return value.TimeBase.Validate()
}

func (value Timestamp) Compare(other Timestamp) (int, error) {
	left, err := value.seconds()
	if err != nil {
		return 0, err
	}

	right, err := other.seconds()
	if err != nil {
		return 0, err
	}

	return left.Cmp(right), nil
}

func (value Timestamp) Add(other Timestamp) (Timestamp, error) {
	left, err := value.seconds()
	if err != nil {
		return Timestamp{}, err
	}

	right, err := other.seconds()
	if err != nil {
		return Timestamp{}, err
	}

	return timestampFromSeconds(left.Add(left, right))
}

func (value Timestamp) Subtract(other Timestamp) (Timestamp, error) {
	left, err := value.seconds()
	if err != nil {
		return Timestamp{}, err
	}

	right, err := other.seconds()
	if err != nil {
		return Timestamp{}, err
	}

	return timestampFromSeconds(left.Sub(left, right))
}

func (value Timestamp) seconds() (*big.Rat, error) {
	if err := value.Validate(); err != nil {
		return nil, fmt.Errorf("invalid timestamp: %w", err)
	}

	base := new(big.Rat).SetFrac64(value.TimeBase.Numerator, value.TimeBase.Denominator)
	return base.Mul(base, new(big.Rat).SetInt64(value.Ticks)), nil
}

func timestampFromSeconds(value *big.Rat) (Timestamp, error) {
	if !value.Num().IsInt64() || !value.Denom().IsInt64() {
		return Timestamp{}, ErrTimeOverflow
	}

	return Timestamp{
		Ticks:    value.Num().Int64(),
		TimeBase: Rational{Numerator: 1, Denominator: value.Denom().Int64()},
	}, nil
}

// TimeRange is [Start, End) in asset-relative presentation time; zero is the asset start.
type TimeRange struct {
	Start Timestamp `json:"start"`
	End   Timestamp `json:"end"`
}

func (interval TimeRange) Validate(duration Timestamp) error {
	if interval.Start.Ticks < 0 {
		return errors.New("range start must not be negative")
	}

	order, err := interval.Start.Compare(interval.End)
	if err != nil {
		return err
	}

	if order >= 0 {
		return errors.New("range end must be after its start")
	}

	order, err = interval.End.Compare(duration)
	if err != nil {
		return err
	}

	if order > 0 {
		return errors.New("range exceeds the asset duration")
	}

	return nil
}

func (interval TimeRange) Duration() (Timestamp, error) {
	order, err := interval.Start.Compare(interval.End)
	if err != nil {
		return Timestamp{}, err
	}

	if interval.Start.Ticks < 0 || order >= 0 {
		return Timestamp{}, errors.New("range must be non-empty, forward and non-negative")
	}

	return interval.End.Subtract(interval.Start)
}

func RescaleTicks(ticks int64, from, to Rational) (int64, error) {
	if err := from.Validate(); err != nil {
		return 0, err
	}
	if err := to.Validate(); err != nil {
		return 0, err
	}
	if from == to {
		return ticks, nil
	}
	var numerator, denominator, remainder big.Int
	numerator.Mul(big.NewInt(ticks), big.NewInt(from.Numerator))
	numerator.Mul(&numerator, big.NewInt(to.Denominator))
	denominator.Mul(big.NewInt(from.Denominator), big.NewInt(to.Numerator))
	numerator.QuoRem(&numerator, &denominator, &remainder)
	remainder.Abs(&remainder).Lsh(&remainder, 1)
	if remainder.Cmp(&denominator) >= 0 {
		if ticks < 0 {
			numerator.Sub(&numerator, big.NewInt(1))
		} else {
			numerator.Add(&numerator, big.NewInt(1))
		}
	}
	if !numerator.IsInt64() {
		return 0, ErrTimeOverflow
	}
	return numerator.Int64(), nil
}
