package daemon

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Environment fingerprint (DEMO1-1184).
//
// Results can depend on the machine a job runs on: the CPU's instruction set
// selects different BLAS and Julia code paths, and toolchain versions change
// numerics and package resolution. Each daemon reports a fingerprint of its
// host with every compute snapshot, and every job records the fingerprint it
// started under next to its code revision and dirty state, so two runs can be
// compared and a host can later be matched against a job's requirements.

// envFingerprint describes the toolchain and CPU a job runs on.
type envFingerprint struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	CPUModel string `json:"cpu_model,omitempty"`
	// ISALevel is the x86-64 micro-architecture level (x86-64-v1 … v4) the
	// CPU supports, empty on other architectures.
	ISALevel string `json:"isa_level,omitempty"`
	Kernel   string `json:"kernel,omitempty"`
	Glibc    string `json:"glibc,omitempty"`
	// Tools maps a tool name to the version found on the daemon's PATH.
	// Missing tools are absent.
	Tools map[string]string `json:"tools,omitempty"`
	At    time.Time         `json:"at"`
}

// fingerprintTools are the toolchains probed with `<tool> --version`.
var fingerprintTools = []string{"julia", "python3", "pypy3", "node"}

const (
	fingerprintRefreshEvery = 30 * time.Minute
	fingerprintToolTimeout  = 10 * time.Second
)

var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.]+)?`)

// fingerprintCache computes the fingerprint at most once per refresh period.
type fingerprintCache struct {
	mu      sync.Mutex
	value   *envFingerprint
	compute func() *envFingerprint
	every   time.Duration
}

func newFingerprintCache() *fingerprintCache {
	return &fingerprintCache{compute: probeEnvFingerprint, every: fingerprintRefreshEvery}
}

// get returns a copy of the current fingerprint, recomputing it when stale.
func (c *fingerprintCache) get() *envFingerprint {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value == nil || time.Since(c.value.At) > c.every {
		c.value = c.compute()
	}
	if c.value == nil {
		return nil
	}
	out := *c.value
	if c.value.Tools != nil {
		out.Tools = make(map[string]string, len(c.value.Tools))
		for k, v := range c.value.Tools {
			out.Tools[k] = v
		}
	}
	return &out
}

func probeEnvFingerprint() *envFingerprint {
	fp := &envFingerprint{OS: runtime.GOOS, Arch: runtime.GOARCH, At: time.Now().UTC(), Tools: map[string]string{}}
	if model, flags := readCPUInfo("/proc/cpuinfo"); model != "" || len(flags) > 0 {
		fp.CPUModel = model
		if runtime.GOARCH == "amd64" {
			fp.ISALevel = x86ISALevel(flags)
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		fp.Kernel = strings.TrimSpace(string(b))
	}
	if out := runVersionCommand("getconf", "GNU_LIBC_VERSION"); out != "" {
		fp.Glibc = firstVersion(out)
	}
	for _, tool := range fingerprintTools {
		if v := firstVersion(runVersionCommand(tool, "--version")); v != "" {
			fp.Tools[tool] = v
		}
	}
	if len(fp.Tools) == 0 {
		fp.Tools = nil
	}
	return fp
}

func runVersionCommand(name string, args ...string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), fingerprintToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	return string(out)
}

// firstVersion extracts the first dotted version number in s.
func firstVersion(s string) string {
	return versionPattern.FindString(s)
}

// readCPUInfo returns the first CPU's model name and flag set.
func readCPUInfo(path string) (string, map[string]bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	var model string
	var flags map[string]bool
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "model name":
			if model == "" {
				model = value
			}
		case "flags":
			if flags == nil {
				flags = map[string]bool{}
				for _, fl := range strings.Fields(value) {
					flags[fl] = true
				}
			}
		}
		if model != "" && flags != nil {
			break
		}
	}
	return model, flags
}

// x86ISALevel maps /proc/cpuinfo flags to the x86-64 psABI level.
func x86ISALevel(flags map[string]bool) string {
	if len(flags) == 0 {
		return ""
	}
	all := func(names ...string) bool {
		for _, n := range names {
			if !flags[n] {
				return false
			}
		}
		return true
	}
	level := "x86-64-v1"
	if !all("cx16", "lahf_lm", "popcnt", "sse4_1", "sse4_2", "ssse3") {
		return level
	}
	level = "x86-64-v2"
	if !all("avx", "avx2", "bmi1", "bmi2", "f16c", "fma", "abm", "movbe", "xsave") {
		return level
	}
	level = "x86-64-v3"
	if !all("avx512f", "avx512bw", "avx512cd", "avx512dq", "avx512vl") {
		return level
	}
	return "x86-64-v4"
}
