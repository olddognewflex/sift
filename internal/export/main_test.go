package export

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain puts a stub tkt first on PATH and unsets TKT_CONFIG, so no test
// can reach the real tkt: this repository may sit under a configured tkt
// board, where a stray call would file real tickets. Tests that need tkt
// put their own fake in front of the stub.
func TestMain(m *testing.M) {
	os.Exit(guardTkt(m))
}

func guardTkt(m *testing.M) int {
	dir, err := os.MkdirTemp("", "sift-tkt-guard-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	stub := "#!/bin/sh\necho 'tkt stub: tests must not call the real tkt' >&2\nexit 2\n"
	if err := os.WriteFile(filepath.Join(dir, "tkt"), []byte(stub), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.Unsetenv("TKT_CONFIG")
	return m.Run()
}
