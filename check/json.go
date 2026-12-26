package check

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy/common"
)

// JSONEqual passes if want and got encode the same JSON value. Object key order
// is ignored, array order is significant, and numbers are compared exactly.
// Options apply to decoded values, with numbers represented by json.Number.
func JSONEqual(t common.T, want, got string, opts ...cmp.Option) bool {
	t.Helper()
	w, err := decodeJSON(want)
	if err != nil {
		t.Error(fmt.Sprintf("invalid JSON in want: %v", err))
		return false
	}
	g, err := decodeJSON(got)
	if err != nil {
		t.Error(fmt.Sprintf("invalid JSON in got: %v", err))
		return false
	}
	return Equal(t, w, g, opts...)
}

func decodeJSON(input string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(input))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if strings.Trim(input[dec.InputOffset():], " \t\r\n") != "" {
		return nil, errors.New("unexpected data after JSON value")
	}
	return normalizeNumbers(value), nil
}

func normalizeNumbers(value any) any {
	switch v := value.(type) {
	case []any:
		for i, child := range v {
			v[i] = normalizeNumbers(child)
		}
	case map[string]any:
		for key, child := range v {
			v[key] = normalizeNumbers(child)
		}
	case json.Number:
		return normalizeNumber(v)
	}
	return value
}

// Keep a decimal coefficient and exponent instead of expanding powers of ten.
// Even a very large exponent then needs space only for its written digits.
func normalizeNumber(number json.Number) json.Number {
	s := number.String()
	var exponent big.Int
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exponent.SetString(s[i+1:], 10) // already validated by the JSON decoder
		s = s[:i]
	}
	unsigned, negative := strings.CutPrefix(s, "-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	digits := whole + fraction
	coefficient := strings.Trim(digits, "0")
	if coefficient == "" {
		return "0"
	}
	trailing := len(digits) - len(strings.TrimRight(digits, "0"))
	exponent.Add(&exponent, big.NewInt(int64(trailing-len(fraction))))
	if negative {
		coefficient = "-" + coefficient
	}
	if exponent.Sign() != 0 {
		coefficient += "e" + exponent.String()
	}
	return json.Number(coefficient)
}
