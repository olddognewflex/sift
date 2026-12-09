package proc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/harness"
)

func TestResolveBinary(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(wd, "bin", "x")
	for _, tc := range []struct{ in, want string }{
		{"", "claude"},
		{"kiro-cli", "kiro-cli"},
		{filepath.Join(".", "bin", "x"), abs},
		{filepath.Join("bin", "x"), abs},
		{"/usr/local/bin/claude", "/usr/local/bin/claude"},
	} {
		if got := ResolveBinary(tc.in, "claude"); got != tc.want {
			t.Errorf("ResolveBinary(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTail(t *testing.T) {
	long := strings.Repeat("a", 600) + "END"
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  \n\t", ""},
		{" oops \n", ": oops"},
		{long, ": …" + long[len(long)-500:]},
	} {
		if got := Tail([]byte(tc.in)); got != tc.want {
			t.Errorf("Tail(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"", 3, ""},
		{"abc", 3, "abc"},
		{"abcd", 3, "abc…"},
	} {
		if got := Truncate(tc.in, tc.n); got != tc.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestMissingBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "no-such-cli")
	o := Run(context.Background(), 5*time.Second, Spec{Binary: bin})
	if o.ExitCode != -1 {
		t.Errorf("exit code = %d, want -1", o.ExitCode)
	}
	err := o.Failure(harness.Meta{})
	if harness.KindOf(err) != harness.ErrUnsupported || !strings.Contains(err.Error(), "start no-such-cli") {
		t.Fatalf("got %v (kind %s)", err, harness.KindOf(err))
	}
}

func TestStartFailureKindPortable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want harness.ErrorKind
	}{
		{"not on PATH", &exec.Error{Name: "claude", Err: exec.ErrNotFound}, harness.ErrUnsupported},
		{"relative PATH entry", &exec.Error{Name: "claude", Err: exec.ErrDot}, harness.ErrUnsupported},
		{"no such file", &fs.PathError{Op: "fork/exec", Path: "/x/claude", Err: fs.ErrNotExist}, harness.ErrUnsupported},
		{"not executable", &exec.Error{Name: "/x/claude", Err: fs.ErrPermission}, harness.ErrUnsupported},
		{"cannot start processes", &fs.PathError{Op: "fork/exec", Path: "claude", Err: errors.ErrUnsupported}, harness.ErrUnsupported},
		{"wrapped missing", fmt.Errorf("start: %w", &fs.PathError{Op: "fork/exec", Err: fs.ErrNotExist}), harness.ErrUnsupported},
		{"unrecognised", errors.New("resource temporarily unavailable"), harness.ErrProcess},
		{"nil", nil, harness.ErrProcess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := startFailureKind(tc.err); got != tc.want {
				t.Errorf("startFailureKind(%v) = %s, want %s", tc.err, got, tc.want)
			}
		})
	}
}

// A start failure that is not known to be permanent reaches the adapter as
// a retryable ErrProcess that still names the binary and wraps the cause.
func TestTransientStartFailureIsRetryable(t *testing.T) {
	cause := &os.SyscallError{Syscall: "pipe", Err: errors.New("too many open files")}
	err := Outcome{RunErr: cause, ExitCode: -1, binary: "/x/claude"}.Failure(harness.Meta{})
	if kind := harness.KindOf(err); kind != harness.ErrProcess || !kind.Retryable() {
		t.Fatalf("kind = %s (%v), want retryable %s", kind, err, harness.ErrProcess)
	}
	if !strings.Contains(err.Error(), "start claude") || !errors.Is(err, cause) {
		t.Errorf("error %v does not name the binary or wrap the cause", err)
	}
}
