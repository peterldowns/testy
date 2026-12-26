package check_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/peterldowns/testy/check"
	"github.com/peterldowns/testy/common"
)

type recordingT struct {
	common.MockT
	message string
}

func (r *recordingT) Error(args ...any) {
	r.Fail()
	r.message = fmt.Sprintln(args...)
}

func softFailure(t *testing.T, run func(common.T) bool, details ...string) string {
	t.Helper()
	r := &recordingT{}
	if run(r) || !r.Failed() || r.FailedNow() {
		t.Fatalf("expected a non-fatal failure, got %q", r.message)
	}
	for _, detail := range details {
		if !strings.Contains(r.message, detail) {
			t.Errorf("missing %q in %q", detail, r.message)
		}
	}
	return r.message
}

func TestFailureFormatting(t *testing.T) {
	t.Parallel()
	diff := softFailure(t, func(mt common.T) bool {
		return check.Equal(mt, []int{1}, []int{2})
	}, "--- want\n+++ got\n", "1", "2")
	if strings.Contains(diff, `\n`) {
		t.Errorf("diff was escaped: %s", diff)
	}
	softFailure(t, func(mt common.T) bool {
		return check.NoError(mt, fmt.Errorf("read failed: %w", io.EOF))
	}, "read failed: EOF")
}

func TestErrorChainAndMessages(t *testing.T) {
	t.Parallel()
	cause := &json.SyntaxError{Offset: 42}
	err := fmt.Errorf("request: %w", errors.Join(io.EOF, cause))
	var syntax *json.SyntaxError
	var other *json.UnmarshalTypeError
	check.ErrorIs(t, err, io.EOF)
	check.ErrorIs(t, nil, nil)
	check.NotErrorIs(t, err, errors.New("EOF"))
	check.ErrorAs(t, err, &syntax)
	check.True(t, syntax == cause)
	check.NotErrorAs(t, err, &other)
	check.ErrorContains(t, err, "request: EOF")
	check.EqualError(t, io.EOF, "EOF")
	softFailure(t, func(mt common.T) bool { return check.ErrorIs(mt, err, io.ErrClosedPipe) }, "request", io.ErrClosedPipe.Error())
	softFailure(t, func(mt common.T) bool { return check.NotErrorIs(mt, err, io.EOF) }, "request", "EOF")
	softFailure(t, func(mt common.T) bool { return check.ErrorAs(mt, err, &other) }, "request", "UnmarshalTypeError")
	softFailure(t, func(mt common.T) bool { return check.NotErrorAs(mt, err, &syntax) }, "request", "SyntaxError")
	softFailure(t, func(mt common.T) bool { return check.ErrorAs(mt, err, nil) }, "pointer")
	softFailure(t, func(mt common.T) bool { return check.NotErrorAs(mt, err, new(int)) }, "pointer")
	softFailure(t, func(mt common.T) bool { return check.EqualError(mt, err, "EOF") }, "request", "EOF")
	softFailure(t, func(mt common.T) bool { return check.ErrorContains(mt, nil, "") }, "<nil>")
	softFailure(t, func(mt common.T) bool { return check.EqualError(mt, nil, "") }, "<nil>")
}

type derefError struct{ msg string }

func (e *derefError) Error() string { return e.msg }

func TestTypedNilErrorDiagnostics(t *testing.T) {
	t.Parallel()
	var typedNil *derefError
	var err error = typedNil
	for _, run := range []func(common.T) bool{
		func(mt common.T) bool { return check.NoError(mt, err) },
		func(mt common.T) bool { return check.EqualError(mt, err, "boom") },
		func(mt common.T) bool { return check.ErrorContains(mt, err, "boom") },
	} {
		msg := softFailure(t, run, "(*check_test.derefError)(nil)")
		if strings.Contains(msg, "PANIC") {
			t.Errorf("typed nil formatting panicked: %q", msg)
		}
	}
}

func TestElementsMatch(t *testing.T) {
	t.Parallel()
	check.ElementsMatch(t, []int{}, nil)
	check.ElementsMatch(t, [][]int{{1}, {2}, {1}}, [][]int{{2}, {1}, {1}})
	check.ElementsMatch(t, []string{"A", "b"}, []string{"B", "a"}, cmp.Comparer(strings.EqualFold))
	// Pairing 1 with 0 first must not prevent the only valid pairing for 0.
	check.ElementsMatch(t, []float64{1, 0}, []float64{0, 2}, cmpopts.EquateApprox(0, 1))
	softFailure(t, func(mt common.T) bool {
		return check.ElementsMatch(mt, []int{1, 1, 2}, []int{1, 2, 2})
	}, "missing: []int{1}", "extra: []int{2}")
	softFailure(t, func(mt common.T) bool { return check.ElementsMatch(mt, nil, []int{3}) }, "extra", "3")
}

func TestJSONEqual(t *testing.T) {
	t.Parallel()
	check.JSONEqual(t, `{"a":[null,1.00,-0,true],"b":"\u0062"}`, ` { "b": "b", "a": [null, 10e-1, 0, true] } `)
	check.JSONEqual(t, `-12.30e+2`, `-1230`)
	check.JSONEqual(t, `1e100000000000000000000`, `10e99999999999999999999`)
	check.JSONEqual(t, `"GO"`, `"go"`, cmp.Comparer(strings.EqualFold))
	softFailure(t, func(mt common.T) bool {
		return check.JSONEqual(mt, `{"id":9007199254740992}`, `{"id":9007199254740993}`)
	}, "id", "9007199254740992", "9007199254740993")
	softFailure(t, func(mt common.T) bool { return check.JSONEqual(mt, `[1,2]`, `[2,1]`) }, "want", "got")
	softFailure(t, func(mt common.T) bool { return check.JSONEqual(mt, `1`, `"1"`) }, "want", "got")
	softFailure(t, func(mt common.T) bool { return check.JSONEqual(mt, `{`, `null`) }, "invalid JSON", "want")
	softFailure(t, func(mt common.T) bool { return check.JSONEqual(mt, `null`, `null false`) }, "invalid JSON", "got")
}

func TestJSONEqualNumberSpellings(t *testing.T) {
	t.Parallel()
	softFailure(t, func(mt common.T) bool {
		return check.JSONEqual(mt, `{"items":[{"code":200,"price":12.50}]}`, `{"items":[{"code":500,"price":8000}]}`)
	}, "items", "code", "200", "500", "price", "12.50", "8000")

	options := cmp.Options{
		cmp.Comparer(strings.EqualFold),
		cmp.Comparer(func(x, y json.Number) bool {
			return x == y || (x == "12.50" && y == "8000") || (y == "12.50" && x == "8000")
		}),
	}
	check.JSONEqual(t, `["GO",12.50,200]`, `["go",8000,2e2]`, options)
	softFailure(t, func(mt common.T) bool {
		return check.JSONEqual(mt, `{"code":200}`, `{"code":500}`, options)
	}, "code", "200", "500")
}

func TestKeysSubstringsAndZeroValues(t *testing.T) {
	t.Parallel()
	type entries map[int][]string
	check.HasKey(t, entries{7: nil}, 7)
	check.Contains(t, "hello", "")
	check.Contains(t, "hello", "ell")
	check.Zero(t, struct{ values []int }{})
	check.Zero[any](t, nil)
	check.NotZero[any](t, int64(0))
	check.NotZero(t, []int{})
	check.NotZero(t, new(int))
	softFailure(t, func(mt common.T) bool { return check.HasKey(mt, entries(nil), 7) }, "7")
	softFailure(t, func(mt common.T) bool { return check.Contains(mt, "hello", "HELLO") }, "hello", "HELLO")
	softFailure(t, func(mt common.T) bool { return check.Zero(mt, []int{}) }, "zero")
	softFailure(t, func(mt common.T) bool { return check.Zero[any](mt, int64(0)) }, "zero")
	softFailure(t, func(mt common.T) bool { return check.NotZero(mt, []int(nil)) }, "zero")
}
