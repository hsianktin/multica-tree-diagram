//go:build !windows

package daemon

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockFreehandSettings takes the same exclusive advisory lock on the task
// home's config.lock that Freehand's own read-modify-write cycles hold, so the
// daemon cannot race a run that is still writing its config. The kernel drops
// the lock if the process dies, so a killed task can never wedge the home.
func lockFreehandSettings(home string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(home, "config.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("flock %s: %w", f.Name(), err)
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}
