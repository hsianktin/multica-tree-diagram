//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

const daemonExecTestPhase = "MULTICA_TEST_DAEMON_EXEC_PHASE"

func TestReplaceDaemonProcessPreservesPID(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestReplaceDaemonProcessHelper")
	cmd.Env = append(os.Environ(), daemonExecTestPhase+"=before")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("exec handoff helper failed: %v\n%s", err, out)
	}

	var pids []int
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 || fields[0] != "handoff-pid" {
			continue
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil {
			t.Fatalf("parse helper pid from %q: %v", scanner.Text(), err)
		}
		pids = append(pids, pid)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan helper output: %v", err)
	}
	if len(pids) != 2 {
		t.Fatalf("helper output = %q, want two pid observations", out)
	}
	if pids[0] != pids[1] {
		t.Fatalf("daemon handoff changed pid from %d to %d", pids[0], pids[1])
	}
}

func TestReplaceDaemonProcessHelper(t *testing.T) {
	switch os.Getenv(daemonExecTestPhase) {
	case "":
		return
	case "before":
		fmt.Printf("handoff-pid %d\n", os.Getpid())
		if err := os.Setenv(daemonExecTestPhase, "after"); err != nil {
			t.Fatal(err)
		}
		attempted, err := replaceDaemonProcess(os.Args[0], []string{"-test.run=TestReplaceDaemonProcessHelper"})
		t.Fatalf("replaceDaemonProcess returned: attempted=%v err=%v", attempted, err)
	case "after":
		fmt.Printf("handoff-pid %d\n", os.Getpid())
	default:
		t.Fatalf("unexpected helper phase %q", os.Getenv(daemonExecTestPhase))
	}
}
