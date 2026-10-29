package domain

import (
	"errors"
	"math/big"
	"strings"
)

const bytesPerMegabyte = 1_000_000

func ParseMegabytes(value string) (int64, error) {
	value = strings.TrimSpace(value)
	decimalPoint := false
	for _, digit := range value {
		if digit == '.' && !decimalPoint {
			decimalPoint = true
			continue
		}
		if digit < '0' || digit > '9' {
			return 0, errors.New("maximum size must be a positive decimal MB value")
		}
	}
	whole, fraction, _ := strings.Cut(value, ".")
	digits, ok := new(big.Int).SetString(whole+fraction, 10)
	if !ok || digits.Sign() <= 0 {
		return 0, errors.New("maximum size must be a positive decimal MB value")
	}
	bytes := digits.Mul(digits, big.NewInt(bytesPerMegabyte))
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(fraction))), nil)
	wholeBytes := bytes.Quo(bytes, scale)
	if !wholeBytes.IsInt64() || wholeBytes.Sign() <= 0 {
		return 0, errors.New("maximum size must fit between 1 and 9223372036854775807 bytes")
	}
	return wholeBytes.Int64(), nil
}
