package check

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"strings"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy/common"
)

// True passes and returns true if x == true.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func True(t common.T, x bool) bool {
	t.Helper()
	if x {
		return true
	}
	t.Error("expected true")
	return false
}

// False passes and returns true if x == false.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func False(t common.T, x bool) bool {
	t.Helper()
	if !x {
		return true
	}
	t.Error("expected false")
	return false
}

// Equal passes and returns true if want == got.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// This is a typesafe check for equality using go-cmp, allowing arguments only
// of the same type to be compared.
//
// You can change the behavior of the equality checking using the go-cmp/cmp
// Options system. For more information, see [the go-cmp documentation](https://pkg.go.dev/github.com/google/go-cmp/cmp#Equal).
func Equal[Type any](t common.T, want Type, got Type, opts ...gocmp.Option) bool {
	t.Helper()
	diff := gocmp.Diff(want, got, opts...)
	if diff == "" {
		return true
	}
	t.Error(fmt.Sprintf("expected want == got\n--- want\n+++ got\n%s", diff))
	return false
}

// NotEqual passes and returns true if want != got.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// This is a typesafe check for inequality using go-cmp, allowing arguments only
// of the same type to be compared.
//
// You can change the behavior of the inequality checking using the go-cmp/cmp
// Options system. For more information, see [the go-cmp documentation](https://pkg.go.dev/github.com/google/go-cmp/cmp#Equal).
func NotEqual[Type any](t common.T, want Type, got Type, opts ...gocmp.Option) bool {
	t.Helper()
	if !gocmp.Equal(want, got, opts...) {
		return true
	}
	t.Error(fmt.Sprintf("expected want != got\nwant: %#v\n got: %#v", want, got))
	return false
}

// LessThan passes and returns true if small < big.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func LessThan[Type cmp.Ordered](t common.T, small Type, big Type) bool {
	t.Helper()
	if small < big {
		return true
	}
	t.Error(fmt.Sprintf("expected %#v < %#v", small, big))
	return false
}

// LessThanOrEqual passes and returns true if small <= big.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func LessThanOrEqual[Type cmp.Ordered](t common.T, small Type, big Type) bool {
	t.Helper()
	if small <= big {
		return true
	}
	t.Error(fmt.Sprintf("expected %#v <= %#v", small, big))
	return false
}

// GreaterThan passes and returns true if big > small.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func GreaterThan[Type cmp.Ordered](t common.T, big Type, small Type) bool {
	t.Helper()
	if big > small {
		return true
	}
	t.Error(fmt.Sprintf("expected %#v > %#v", big, small))
	return false
}

// GreaterThanOrEqual passes and returns true if big >= small.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func GreaterThanOrEqual[Type cmp.Ordered](t common.T, big Type, small Type) bool {
	t.Helper()
	if big >= small {
		return true
	}
	t.Error(fmt.Sprintf("expected %#v >= %#v", big, small))
	return false
}

// Error passes and returns true if err != nil.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func Error(t common.T, err error) bool {
	t.Helper()
	if err != nil {
		return true
	}
	t.Error(fmt.Sprintf("expected non-<nil> error, received %#v", err))
	return false
}

// NoError passes and returns true if err == nil
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
func NoError(t common.T, err error) bool {
	t.Helper()
	if err == nil {
		return true
	}
	t.Error(fmt.Sprintf("expected <nil> error, received %s", formatError(err)))
	return false
}

// ErrorIs passes if err or an error it wraps matches target via errors.Is.
func ErrorIs(t common.T, err, target error) bool {
	t.Helper()
	if errors.Is(err, target) {
		return true
	}
	t.Error(fmt.Sprintf("expected errors.Is(err, target) to be true\n   err: %s\n target: %s", formatError(err), formatError(target)))
	return false
}

// NotErrorIs passes if errors.Is(err, target) is false.
func NotErrorIs(t common.T, err, target error) bool {
	t.Helper()
	if !errors.Is(err, target) {
		return true
	}
	t.Error(fmt.Sprintf("expected errors.Is(err, target) to be false\n   err: %s\n target: %s", formatError(err), formatError(target)))
	return false
}

// ErrorAs passes if errors.As finds a match and sets target to it.
func ErrorAs(t common.T, err error, target any) bool {
	t.Helper()
	return checkErrorAs(t, err, target, true)
}

// NotErrorAs passes if errors.As finds no match. On a match it sets target.
func NotErrorAs(t common.T, err error, target any) bool {
	t.Helper()
	return checkErrorAs(t, err, target, false)
}

func checkErrorAs(t common.T, err error, target any, want bool) bool {
	t.Helper()
	ptr := reflect.ValueOf(target)
	if ptr.Kind() != reflect.Pointer || ptr.IsNil() ||
		(ptr.Type().Elem().Kind() != reflect.Interface && !ptr.Type().Elem().Implements(reflect.TypeOf((*error)(nil)).Elem())) {
		t.Error(fmt.Sprintf("expected a non-nil pointer to an error type or interface, received %T", target))
		return false
	}
	if errors.As(err, target) == want {
		return true
	}
	t.Error(fmt.Sprintf("expected errors.As(err, target) to be %t\n   err: %s (%T)\n target type: %s", want, formatError(err), err, ptr.Type().Elem()))
	return false
}

// EqualError passes if err is non-nil and its message equals message.
func EqualError(t common.T, err error, message string) bool {
	t.Helper()
	if !isNil(err) && err.Error() == message {
		return true
	}
	t.Error(fmt.Sprintf("expected error message %q, received %s", message, formatError(err)))
	return false
}

// ErrorContains passes if err is non-nil and its message contains substr.
func ErrorContains(t common.T, err error, substr string) bool {
	t.Helper()
	if !isNil(err) && strings.Contains(err.Error(), substr) {
		return true
	}
	t.Error(fmt.Sprintf("expected error message to contain %q, received %s", substr, formatError(err)))
	return false
}

func formatError(err error) string {
	if err == nil {
		return "<nil>"
	}
	if isNil(err) {
		return fmt.Sprintf("(%T)(nil)", err)
	}
	return err.Error()
}

// Contains passes if s contains substr.
func Contains(t common.T, s, substr string) bool {
	t.Helper()
	if strings.Contains(s, substr) {
		return true
	}
	t.Error(fmt.Sprintf("expected %q to contain %q", s, substr))
	return false
}

// HasKey passes if m contains key, even when the associated value is zero.
func HasKey[K comparable, V any](t common.T, m map[K]V, key K) bool {
	t.Helper()
	if _, ok := m[key]; ok {
		return true
	}
	t.Error(fmt.Sprintf("expected map to contain key %#v", key))
	return false
}

// Zero passes if v is the zero value of its type.
func Zero[Type any](t common.T, v Type) bool {
	t.Helper()
	if reflect.ValueOf(&v).Elem().IsZero() {
		return true
	}
	t.Error(fmt.Sprintf("expected zero value, received %#v", v))
	return false
}

// NotZero passes if v is not the zero value of its type.
func NotZero[Type any](t common.T, v Type) bool {
	t.Helper()
	if !reflect.ValueOf(&v).Elem().IsZero() {
		return true
	}
	t.Error(fmt.Sprintf("expected non-zero value, received %#v", v))
	return false
}

// In passes and returns true if want is an element of slice.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// You can change the behavior of the equality checking using the go-cmp/cmp
// Options system. For more information, see [the go-cmp documentation](https://pkg.go.dev/github.com/google/go-cmp/cmp#Equal).
func In[Type any](t common.T, element Type, slice []Type, opts ...gocmp.Option) bool {
	t.Helper()
	for _, value := range slice {
		if gocmp.Equal(element, value, opts...) {
			return true
		}
	}
	t.Error(fmt.Sprintf("expected slice to contain element:\nelement: %#v\n", element))
	return false
}

// NotIn passes and returns true if want is not an element of slice.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// You can change the behavior of the inequality checking using the go-cmp/cmp
// Options system. For more information, see [the go-cmp documentation](https://pkg.go.dev/github.com/google/go-cmp/cmp#Equal).
func NotIn[Type any](t common.T, element Type, slice []Type, opts ...gocmp.Option) bool {
	t.Helper()
	for _, value := range slice {
		if gocmp.Equal(element, value, opts...) {
			t.Error(fmt.Sprintf("expected slice to not contain element\nelement: %#v\n  found: %#v", element, value))
			return false
		}
	}
	return true
}

// Nil passes and returns true if val == nil.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// Uses reflection because Go doesn't have a type constraint for "nilable".
// Can return false for the following types:
//
//   - error
//   - pointer
//   - interface
//   - map
//   - slice
//   - channel
//   - function
//   - unsafe.Pointer
func Nil(t common.T, val any) bool {
	t.Helper()
	if isNil(val) {
		return true
	}
	t.Error(fmt.Sprintf("expected <nil>, received %#v", val))
	return false
}

// NotNil passes and returns true if val != nil.
//
// Otherwise, the test is marked as failed with t.Error(), this function returns
// false, and the test continues running.
//
// Uses reflection because Go doesn't have a type constraint for "nilable".
// Can return false for the following types:
//
//   - error
//   - pointer
//   - interface
//   - map
//   - slice
//   - channel
//   - function
//   - unsafe.Pointer
func NotNil(t common.T, v any) bool {
	t.Helper()
	if !isNil(v) {
		return true
	}
	t.Error(fmt.Sprintf("expected non-<nil> value, received %#v", v))
	return false
}

// reflection-based implementation
func isNil(object any) bool {
	if object == nil {
		return true
	}

	value := reflect.ValueOf(object)
	switch value.Kind() {
	case
		reflect.Chan,
		reflect.Func,
		reflect.Interface,
		reflect.Map,
		reflect.Pointer,
		reflect.Slice,
		reflect.UnsafePointer:
		return value.IsNil()
	default:
		return false
	}
}
