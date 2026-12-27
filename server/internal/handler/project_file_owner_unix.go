//go:build unix

package handler

import (
	"os"
	"syscall"
)

func preserveProjectOwner(out *os.File, info os.FileInfo) error {
	old, ok := info.Sys().(*syscall.Stat_t)
	if !ok || old.Nlink != 1 {
		return os.ErrPermission
	}
	next, err := out.Stat()
	if err != nil {
		return err
	}
	owner := next.Sys().(*syscall.Stat_t)
	if old.Uid == owner.Uid && old.Gid == owner.Gid {
		return nil
	}
	return out.Chown(int(old.Uid), int(old.Gid))
}
