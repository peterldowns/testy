package assert_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy/assert"
	"github.com/peterldowns/testy/common"
)

func TestTypedAssertions(t *testing.T) {
	t.Parallel()
	cause := &json.SyntaxError{Offset: 3}
	err := fmt.Errorf("decode: %w", cause)
	var syntax *json.SyntaxError
	var other *json.UnmarshalTypeError
	assert.ErrorIs(t, err, cause)
	assert.NotErrorIs(t, err, io.EOF)
	assert.ErrorAs(t, err, &syntax)
	assert.True(t, cause == syntax)
	assert.NotErrorAs(t, err, &other)
	assert.EqualError(t, io.EOF, "EOF")
	assert.ErrorContains(t, err, "decode")
	assert.HasKey(t, map[string]int{"n": 0}, "n")
	assert.Contains(t, "abc", "b")
	assert.Zero(t, []int(nil))
	assert.NotZero(t, []int{})
	fold := cmp.Comparer(strings.EqualFold)
	assert.ElementsMatch(t, []string{"abc", "def"}, []string{"DEF", "ABC"}, fold)
	assert.JSONEqual(t, `{"key":"abc"}`, `{"key":"ABC"}`, fold)
}

func TestTypedAssertionFailures(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("read: %w", io.EOF)
	for name, run := range map[string]func(common.T){
		"ErrorIs":       func(t common.T) { assert.ErrorIs(t, err, errors.New("EOF")) },
		"NotErrorIs":    func(t common.T) { assert.NotErrorIs(t, err, io.EOF) },
		"ErrorAs":       func(t common.T) { assert.ErrorAs(t, err, new(*json.SyntaxError)) },
		"NotErrorAs":    func(t common.T) { assert.NotErrorAs(t, err, new(interface{ Unwrap() error })) },
		"EqualError":    func(t common.T) { assert.EqualError(t, err, "EOF") },
		"ErrorContains": func(t common.T) { assert.ErrorContains(t, nil, "") },
		"HasKey":        func(t common.T) { assert.HasKey(t, map[string]int{}, "n") },
		"Contains":      func(t common.T) { assert.Contains(t, "abc", "B") },
		"Zero":          func(t common.T) { assert.Zero(t, []int{}) },
		"NotZero":       func(t common.T) { assert.NotZero(t, []int(nil)) },
		"ElementsMatch": func(t common.T) { assert.ElementsMatch(t, []int{1, 1}, []int{1}) },
		"JSONEqual":     func(t common.T) { assert.JSONEqual(t, `null`, `null 0`) },
	} {
		mt := &common.MockT{}
		run(mt)
		if !mt.FailedNow() {
			t.Errorf("%s did not stop the test", name)
		}
	}
}
