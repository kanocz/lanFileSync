package netcond

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// The kernel must accept both requests. Without Wi-Fi support it answers
// the first with ENOENT, and the second is not tried.
func TestKernelSSID(t *testing.T) {
	if _, err := kernelSSID(); err != nil && !errors.Is(err, unix.ENOENT) {
		t.Error(err)
	}
}
