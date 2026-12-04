// QA Author — adversarial tests for the tkt client, second pass
// Break-It dimensions covered: partial failure (the index cannot be saved
// while a pending mark is being taken back), encoding & input (tkt create
// output that is not exactly one JSON object with a usable key: keys that
// look like flags, hold blanks, or are numbers; trailing output; several
// objects; terminal escapes).
package export

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/storage"
)

// readOnlyExportDir makes the run's export directory read-only when the
// pending mark is in place, so taking it back cannot be saved.
func readOnlyExportDir(t *testing.T, run *storage.Run, also func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	dir := run.Path(storage.ExportDir)
	setHook(t, &beforeCreate, func() {
		mustT(t, os.Chmod(dir, 0o555))
		also()
	})
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
}

// Ctrl-C before tkt create starts, with the index unsaveable: the error
// is still the cancellation, and also says the index was not written; the
// mark stays, so nothing can be filed twice.
func TestCreateCancelledRestoreSaveFails(t *testing.T) {
	run, log := tktRun(t, createOK)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readOnlyExportDir(t, run, cancel)
	_, err := Run(ctx, tktOpts(run))
	if !errors.Is(err, context.Canceled) || err == context.Canceled || !strings.Contains(err.Error(), "write "+storage.ExportIndexFile) {
		t.Fatalf("err = %v, want the cancellation joined with the failed write", err)
	}
	if got := calls(t, log); got != "cfg" {
		t.Errorf("tkt calls = %q, want no create", got)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || !e.Pending {
		t.Errorf("entry = %+v, want the pending mark left in place", e)
	}
}

// tkt gone before the create, with the index unsaveable: the error says
// tkt never ran, nothing was created, and the index was not written.
func TestCreateNotStartedRestoreSaveFails(t *testing.T) {
	run, _ := tktRun(t, createOK)
	empty := t.TempDir()
	readOnlyExportDir(t, run, func() { os.Setenv("PATH", empty) })
	_, err := Run(context.Background(), tktOpts(run))
	if err == nil {
		t.Fatal("export succeeded")
	}
	for _, want := range []string{"tkt create: could not start", "no ticket was created", "write " + storage.ExportIndexFile} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
}

// Only stdout that is exactly one JSON object with a usable "key" gives a
// key. Anything else leaves the finding pending, quoting the output
// without letting it drive the terminal, and the ticket is not labelled.
func TestCreateOutputMustBeOneObjectWithUsableKey(t *testing.T) {
	ok := map[string]string{
		"extra fields":           `printf '{"key": "K-1", "id": 7, "url": "https://x/K-1", "fields": {"a": [1]}}\n'`,
		"stderr noise, exit 0":   `echo 'warning: deprecated' >&2; echo '{"key": "K-1"}'`,
		"github style key":       `echo '{"key": "#12"}'`,
		"blank lines around":     `printf '\n\n{"key": "K-1"}\n\n'`,
		"key with slash and dot": `echo '{"key": "group/proj.K-1"}'`,
	}
	want := map[string]string{"github style key": "#12", "key with slash and dot": "group/proj.K-1"}
	for name, create := range ok {
		t.Run(name, func(t *testing.T) {
			run, log := tktRun(t, create)
			if _, err := Run(context.Background(), tktOpts(run)); err != nil {
				t.Fatal(err)
			}
			key := want[name]
			if key == "" {
				key = "K-1"
			}
			if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || e.Key != key || !e.Labeled || e.Pending {
				t.Errorf("entry = %+v, want %s labelled", e, key)
			}
			if got := calls(t, log); got != "cfg create edit" {
				t.Errorf("tkt calls = %q", got)
			}
		})
	}
	bad := map[string]string{
		"empty":                  `true`,
		"null":                   `echo null`,
		"array":                  `echo '[{"key": "K-1"}]'`,
		"number key":             `echo '{"key": 123}'`,
		"null key":               `echo '{"key": null}'`,
		"flag key":               `echo '{"key": "--help"}'`,
		"dash key":               `echo '{"key": "-K-1"}'`,
		"key with blank":         `echo '{"key": "K 1"}'`,
		"key with newline":       `echo '{"key": "K-1\n"}'`,
		"relative path key":      `echo '{"key": "../K-1"}'`,
		"two objects":            `echo '{"key": "K-1"}'; echo '{"key": "K-2"}'`,
		"trailing garbage":       `echo '{"key": "K-1"} and more'`,
		"progress line first":    `echo 'Creating ticket...'; echo '{"key": "K-1"}'`,
		"byte order mark":        `printf '\357\273\277{"key": "K-1"}\n'`,
		"terminal escape":        `printf '\033]0;owned\007\033[2J{"key": "-x"}\n'`,
		"text with key embedded": `echo 'Created K-1'`,
	}
	for name, create := range bad {
		t.Run(name, func(t *testing.T) {
			run, log := tktRun(t, create)
			_, err := Run(context.Background(), tktOpts(run))
			if err == nil || !strings.Contains(err.Error(), "tkt create printed no usable ticket key") || !strings.Contains(err.Error(), "a ticket may have been created") {
				t.Fatalf("err = %v", err)
			}
			if strings.ContainsAny(err.Error(), "\x1b\x07") {
				t.Errorf("error passes tkt's output to the terminal raw: %q", err)
			}
			if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || !e.Pending || e.Key != "" {
				t.Errorf("entry = %+v, want pending", e)
			}
			if got := calls(t, log); got != "cfg create" {
				t.Errorf("tkt calls = %q, want no edit", got)
			}
		})
	}
}
