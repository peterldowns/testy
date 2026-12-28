package testy

import (
	"fmt"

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
