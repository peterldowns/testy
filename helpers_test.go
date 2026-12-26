package testy_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/peterldowns/testy"
	"github.com/peterldowns/testy/assert"
	"github.com/peterldowns/testy/check"
	"github.com/peterldowns/testy/common"
)

type commentRecorder struct {
	common.MockT
	message string
}

func (r *commentRecorder) Error(args ...any) {
	r.Fail()
	r.message = fmt.Sprintln(args...)
}

type countedString int

func (s *countedString) String() string {
	*s++
	return "request"
}

func TestComment(t *testing.T) {
	t.Parallel()
	mt := &commentRecorder{}
	var calls countedString
	outer := testy.Comment(mt, "%s %d", &calls, 42)
	inner := testy.Comment(outer, "field %q", "name")
	check.True(inner, true)
	check.Equal(t, countedString(0), calls)
	assert.True(inner, false)
	check.Equal(t, countedString(1), calls)
	check.True(t, inner.Failed())
	check.True(t, mt.FailedNow())
	check.Equal(t, `request 42: field "name": expected true`, strings.TrimSpace(mt.message))
}

func TestCommentLiteral(t *testing.T) {
	t.Parallel()
	mt := &commentRecorder{}
	outer := testy.Comment(mt, "100% done: %s %%")
	check.True(testy.Comment(outer, "attempt %d", 2), false)
	check.Equal(t, "100% done: %s %%: attempt 2: expected true", strings.TrimSpace(mt.message))
}

func TestCommentHelperFrame(t *testing.T) {
	_, file, line, _ := runtime.Caller(0)
	if os.Getenv("TESTY_COMMENT_FRAME_CHILD") == "1" {
		check.True(testy.Comment(t, "invoice %d", 42), false)
		return
	}
	t.Parallel()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.v", "-test.run=^TestCommentHelperFrame$")
	cmd.Env = append(os.Environ(), "TESTY_COMMENT_FRAME_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected child test to fail, output:\n%s", out)
	}
	want := fmt.Sprintf("%s:%d: invoice 42: expected true", filepath.Base(file), line+2)
	found := false
	for _, outLine := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(outLine) == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected failure line %q, got:\n%s", want, out)
	}
}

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
