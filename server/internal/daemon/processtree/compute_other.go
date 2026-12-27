//go:build !linux

package processtree

import "os/exec"

// ComputeCommand uses the platform process tree controller directly.
func ComputeCommand(argv []string) *exec.Cmd { return exec.Command(argv[0], argv[1:]...) }
func MaybeRunComputeHelper()                 {}
