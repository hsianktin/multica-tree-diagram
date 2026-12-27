//go:build linux

package processtree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const computeHelperArg = "__multica_compute_reaper"

// ComputeCommand isolates adoption and wait4 to one job. /proc/self/exe
// continues to name this build even while an update replaces the binary.
func ComputeCommand(argv []string) *exec.Cmd {
	cmd := exec.Command("/proc/self/exe", append([]string{computeHelperArg}, argv...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	return cmd
}

// MaybeRunComputeHelper handles the private entry point before CLI startup.
// The helper is the process group leader. Children that call setsid escape
// group signals, but become its children when their parents exit.
func MaybeRunComputeHelper() {
	if len(os.Args) < 3 || os.Args[1] != computeHelperArg {
		return
	}
	code, err := runComputeHelper(os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "compute supervisor:", err)
	}
	os.Exit(code)
}

func runComputeHelper(argv []string) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return 1, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// The outer controller already sent TERM to the group. Leave time for
	// adoption and reaping before it escalates to KILL.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = gracefulStopTimeout / 2
	err := cmd.Run()
	if cleanupErr := reapComputeChildren(); cleanupErr != nil {
		return 1, cleanupErr
	}
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return code, nil
		}
		return 128 + int(exit.Sys().(syscall.WaitStatus).Signal()), nil
	}
	return 1, err
}

// Only this process reaps its children. A listed child cannot have its PID
// reused until the next wait4. Repeat for grandchildren adopted on each exit.
func reapComputeChildren() error {
	deadline := time.Now().Add(processTreeFinishTimeout)
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		if errors.Is(err, unix.ECHILD) {
			return nil
		}
		if errors.Is(err, unix.EINTR) || pid > 0 {
			continue
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("compute descendants still active")
		}
		// Linux records children per thread, including orphan adoptions.
		threads, err := os.ReadDir("/proc/self/task")
		if err != nil {
			return err
		}
		for _, thread := range threads {
			raw, err := os.ReadFile(filepath.Join("/proc/self/task", thread.Name(), "children"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for _, field := range strings.Fields(string(raw)) {
				child, err := strconv.Atoi(field)
				if err != nil || child <= 0 {
					return fmt.Errorf("invalid child pid %q", field)
				}
				if err := unix.Kill(child, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
					return err
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}
