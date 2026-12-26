package testy

import (
	"fmt"
	"reflect"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy/common"
)

// Comment adds context to errors reported through the returned T. The comment
// is literal without args and formatted only on failure otherwise. Nested
// comments appear outermost first.
func Comment(t common.T, format string, args ...any) common.T {
	t.Helper()
	return &commentT{T: t, format: format, args: args}
}

type commentT struct {
	common.T
	format string
	args   []any
}

func (t *commentT) Error(args ...any) {
	t.Helper()
	comment := t.format
	if len(t.args) != 0 {
		comment = fmt.Sprintf(comment, t.args...)
	}
	message := make([]any, 1, len(args)+1)
	message[0] = comment + ":"
	t.T.Error(append(message, args...)...)
}

// EquateErrorMessages compares errors by message, even when their concrete
// types differ or they are nested inside other values. Typed nil errors only
// match other typed nil errors; their Error methods are never called.
func EquateErrorMessages() cmp.Option {
	return cmp.FilterValues(func(x, y any) bool {
		_, xErr := x.(error)
		_, yErr := y.(error)
		return xErr && yErr
	}, cmp.Comparer(func(x, y any) bool {
		xNil, yNil := nilError(x), nilError(y)
		if xNil || yNil {
			return xNil && yNil
		}
		return x.(error).Error() == y.(error).Error()
	}))
}

func nilError(err any) bool {
	v := reflect.ValueOf(err)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
