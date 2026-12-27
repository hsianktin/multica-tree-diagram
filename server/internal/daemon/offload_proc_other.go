//go:build !linux

package daemon

import (
	"errors"
	"os"
	"runtime"
	"time"
)

func offRootFilesystem(string) bool { return true }

// Off Linux the daemon cannot read per-process counters or pin CPUs: test runs
// still run, unpinned, and the profile carries only wall time and CPU time.

func sampleJobTree(_ int) (offloadSample, []int) {
	return offloadSample{}, nil
}

func chooseTestCPU(int) (int, bool) { return 0, false }

func pinCurrentThread(int) error { return errors.New("cpu pinning is only supported on linux") }

func enforceAffinity([]int, int) int { return 0 }

func processAffinity(int) []int { return nil }

type basicHostProbe struct{}

func (basicHostProbe) snapshot(string) (hostSnapshot, error) {
	h := hostSnapshot{At: time.Now().UTC(), CPUs: runtime.NumCPU()}
	h.Hostname, _ = os.Hostname()
	return h, nil
}

func defaultHostProbe() hostProbe { return basicHostProbe{} }

const offloadAffinitySupported = false

func processRusage(*os.ProcessState) (rss, read, write int64, ok bool) { return 0, 0, 0, false }
