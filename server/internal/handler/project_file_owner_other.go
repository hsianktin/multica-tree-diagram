//go:build !unix

package handler

import "os"

func preserveProjectOwner(*os.File, os.FileInfo) error { return os.ErrPermission }
