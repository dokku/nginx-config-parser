//go:build unix

package nginxconfig

import (
	"syscall"
	"testing"
)

// makeFIFO creates a named pipe at path
func makeFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
}
