package testy_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy"
	"github.com/peterldowns/testy/check"
)

type codedError struct {
	Code    int
	Message string
}

func (e *codedError) Error() string { return e.Message }

func TestEquateErrorMessages(t *testing.T) {
	t.Parallel()
	a := &codedError{Code: 1, Message: "bad input"}
	b := &codedError{Code: 2, Message: "bad input"}
	opt := testy.EquateErrorMessages()
	check.NotEqual(t, a, b)
	check.Equal(t, a, b, opt)
	check.Equal(t, []error{a}, []error{errors.New("bad input")}, opt)
	check.True(t, cmp.Equal(a, errors.New("bad input"), opt))
	check.NotEqual(t, []error{a}, []error{errors.New("different")}, opt)
	var typedNil *codedError
	check.Equal(t, []error{typedNil}, []error{typedNil}, opt)
	check.False(t, cmp.Equal([]error{typedNil}, []error{a}, opt))
	check.False(t, cmp.Equal([]error{nil}, []error{a}, opt))
}
