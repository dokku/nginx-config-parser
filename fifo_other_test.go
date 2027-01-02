//go:build !unix

package nginxconfig

import "testing"

// makeFIFO creates a named pipe at path where the system has them, and does nothing elsewhere
func makeFIFO(t *testing.T, path string) {
	t.Helper()
}
