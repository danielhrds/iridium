package domain

import (
	"errors"
	"math"
	"testing"
)

func seconds(ticks int64) Timestamp {
	return Timestamp{Ticks: ticks, TimeBase: Rational{Numerator: 1, Denominator: 1}}
}

func TestTimestampCompare(t *testing.T) {
	for _, test := range []struct {
		name        string
		left, right Timestamp
		want        int
	}{
		{"equivalent bases", Timestamp{3003, Rational{1, 90000}}, Timestamp{1001, Rational{1, 30000}}, 0},
		{"single tick", Timestamp{3003, Rational{1, 90000}}, Timestamp{3004, Rational{1, 90000}}, -1},
		{"negative timestamp", seconds(-1), seconds(0), -1},
		{"above float precision", seconds(math.MaxInt64), seconds(math.MaxInt64 - 1), 1},
		{"large products", Timestamp{math.MaxInt64, Rational{math.MaxInt64, 1}}, seconds(math.MaxInt64), 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.left.Compare(test.right)
			if err != nil || got != test.want {
				t.Fatalf("comparison = %d, %v; want %d", got, err, test.want)
			}
		})
	}

	invalid := Timestamp{Ticks: 1, TimeBase: Rational{Numerator: 1}}
	if _, err := seconds(1).Compare(invalid); err == nil {
		t.Fatal("accepted a zero time-base denominator")
	}

	if _, err := invalid.Compare(seconds(1)); err == nil {
		t.Fatal("accepted an invalid left timestamp")
	}
}

func TestExactTimestampArithmetic(t *testing.T) {
	third := Timestamp{1, Rational{1, 3}}
	sixth := Timestamp{1, Rational{1, 6}}
	half, err := third.Add(sixth)
	if err != nil {
		t.Fatal(err)
	}

	if order, err := half.Compare(Timestamp{1, Rational{1, 2}}); err != nil || order != 0 {
		t.Fatalf("1/3 + 1/6 was rounded: %#v, %v", half, err)
	}

	result, err := third.Subtract(sixth)
	if err != nil {
		t.Fatal(err)
	}

	if order, err := result.Compare(sixth); err != nil || order != 0 {
		t.Fatalf("1/3 - 1/6 was rounded: %#v, %v", result, err)
	}

	negative, err := sixth.Subtract(third)
	if err != nil {
		t.Fatal(err)
	}

	if order, err := negative.Compare(Timestamp{-1, Rational{1, 6}}); err != nil || order != 0 {
		t.Fatalf("negative timestamp difference was lost: %#v, %v", negative, err)
	}

	zero, err := seconds(math.MaxInt64).Subtract(seconds(math.MaxInt64))
	if err != nil || zero.Ticks != 0 || zero.Validate() != nil {
		t.Fatalf("large equal timestamps did not cancel: %#v, %v", zero, err)
	}

	if _, err := seconds(math.MaxInt64).Add(seconds(1)); !errors.Is(err, ErrTimeOverflow) {
		t.Fatalf("expected numerator overflow, got %v", err)
	}

	if _, err := seconds(math.MinInt64).Subtract(seconds(1)); !errors.Is(err, ErrTimeOverflow) {
		t.Fatalf("expected negative overflow, got %v", err)
	}

	left := Timestamp{1, Rational{1, 4_000_000_007}}
	right := Timestamp{1, Rational{1, 4_000_000_009}}
	if _, err := left.Add(right); !errors.Is(err, ErrTimeOverflow) {
		t.Fatalf("expected denominator overflow, got %v", err)
	}
}

func TestTimeRange(t *testing.T) {
	interval := TimeRange{Start: seconds(10), End: Timestamp{600, Rational{1, 30}}}
	if err := interval.Validate(seconds(20)); err != nil {
		t.Fatal(err)
	}

	duration, err := interval.Duration()
	if err != nil {
		t.Fatal(err)
	}

	if order, err := duration.Compare(seconds(10)); err != nil || order != 0 {
		t.Fatalf("wrong range duration: %#v, %v", duration, err)
	}

	for _, invalid := range []TimeRange{
		{seconds(10), seconds(10)}, {seconds(20), seconds(10)},
		{seconds(-1), seconds(1)}, {seconds(19), seconds(21)},
		{Timestamp{}, seconds(1)},
	} {
		if err := invalid.Validate(seconds(20)); err == nil {
			t.Fatalf("accepted invalid range: %#v", invalid)
		}
	}
}
