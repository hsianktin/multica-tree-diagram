//go:build linux

package daemon

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Reject the unmounted /mnt/storage directory on the system disk.
func offRootFilesystem(path string) bool {
	var root, work unix.Stat_t
	return unix.Stat("/", &root) == nil && unix.Stat(path, &work) == nil && root.Dev != work.Dev
}

// clockTicks is USER_HZ, the unit of utime/stime in /proc/<pid>/stat. It is
// 100 on every Linux architecture Go supports.
const clockTicks = 100

type procStat struct {
	pid, ppid, pgrp int
	cpuTicks        uint64
	rssPages        int64
}

func readProcStat(pid int) (procStat, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	// comm is parenthesised and may contain spaces; parse after the last ')'.
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return procStat{}, false
	}
	fields := strings.Fields(string(raw[end+1:]))
	// fields[0]=state, [1]=ppid, [2]=pgrp, [11]=utime, [12]=stime,
	// [13]=cutime, [14]=cstime, [21]=rss
	if len(fields) < 22 {
		return procStat{}, false
	}
	ppid, _ := strconv.Atoi(fields[1])
	pgrp, _ := strconv.Atoi(fields[2])
	var ticks uint64
	// cutime/cstime are the CPU of children this process already reaped.
	// Those children are gone from /proc, so adding them counts a shell's
	// short-lived workers exactly once.
	for _, i := range []int{11, 12, 13, 14} {
		n, _ := strconv.ParseUint(fields[i], 10, 64)
		ticks += n
	}
	rss, _ := strconv.ParseInt(fields[21], 10, 64)
	return procStat{pid: pid, ppid: ppid, pgrp: pgrp, cpuTicks: ticks, rssPages: rss}, true
}

func readProcIO(pid int) (read, write int64) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/io")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		switch key {
		case "read_bytes":
			read = n
		case "write_bytes":
			write = n
		}
	}
	return read, write
}

// jobProcesses returns the job's process tree: the root, its process group
// (processtree starts jobs with Setpgid), and every descendant by parent link,
// so a child that moved to its own group is still counted.
func jobProcesses(root int) []procStat {
	if root <= 0 {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	all := make([]procStat, 0, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if st, ok := readProcStat(pid); ok {
			all = append(all, st)
		}
	}
	in := map[int]bool{}
	for _, st := range all {
		if st.pid == root || st.pgrp == root {
			in[st.pid] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, st := range all {
			if !in[st.pid] && in[st.ppid] {
				in[st.pid] = true
				changed = true
			}
		}
	}
	out := make([]procStat, 0, len(in))
	for _, st := range all {
		if in[st.pid] {
			out = append(out, st)
		}
	}
	return out
}

// sampleJobTree measures the job's process tree now.
func sampleJobTree(root int) (offloadSample, []int) {
	procs := jobProcesses(root)
	pageSize := int64(os.Getpagesize())
	s := offloadSample{Processes: len(procs)}
	pids := make([]int, 0, len(procs))
	var ticks uint64
	for _, p := range procs {
		ticks += p.cpuTicks
		s.RSSBytes += p.rssPages * pageSize
		r, w := readProcIO(p.pid)
		s.ReadBytes += r
		s.WriteBytes += w
		pids = append(pids, p.pid)
	}
	s.CPUSeconds = float64(ticks) / clockTicks
	return s, pids
}

// chooseTestCPU picks the CPU a test run is pinned to: the allowed CPUs are
// rotated by the job's sequence number so concurrent tests spread out.
func chooseTestCPU(seq int) (int, bool) {
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(0, &set); err != nil {
		return 0, false
	}
	cpus := make([]int, 0, set.Count())
	for i := 0; i < runtime.NumCPU()*4 && len(cpus) < set.Count(); i++ {
		if set.IsSet(i) {
			cpus = append(cpus, i)
		}
	}
	if len(cpus) == 0 {
		return 0, false
	}
	// Prefer high-numbered CPUs; the daemon and agents tend to land low.
	return cpus[len(cpus)-1-(seq%len(cpus))], true
}

// pinCurrentThread restricts the calling OS thread to one CPU. The caller must
// hold runtime.LockOSThread and must not unlock it: a child forked from this
// thread inherits the mask, and the thread is discarded when the locked
// goroutine exits.
func pinCurrentThread(cpu int) error {
	var set unix.CPUSet
	set.Set(cpu)
	return unix.SchedSetaffinity(0, &set)
}

// enforceAffinity re-pins any process of the tree that left the single CPU
// (a job may reset its own affinity). It returns how many it corrected.
func enforceAffinity(pids []int, cpu int) int {
	fixed := 0
	for _, pid := range pids {
		var cur unix.CPUSet
		if err := unix.SchedGetaffinity(pid, &cur); err != nil {
			continue
		}
		if cur.Count() == 1 && cur.IsSet(cpu) {
			continue
		}
		var want unix.CPUSet
		want.Set(cpu)
		if unix.SchedSetaffinity(pid, &want) == nil {
			fixed++
		}
	}
	return fixed
}

func processAffinity(pid int) []int {
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(pid, &set); err != nil {
		return nil
	}
	var out []int
	for i := 0; i < 1024 && len(out) < set.Count(); i++ {
		if set.IsSet(i) {
			out = append(out, i)
		}
	}
	return out
}

type linuxHostProbe struct{}

func (linuxHostProbe) snapshot(path string) (hostSnapshot, error) {
	h := hostSnapshot{At: time.Now().UTC(), CPUs: runtime.NumCPU()}
	h.Hostname, _ = os.Hostname()
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			fields := strings.Fields(value)
			if len(fields) == 0 {
				continue
			}
			kb, _ := strconv.ParseInt(fields[0], 10, 64)
			switch key {
			case "MemTotal":
				h.MemTotal = kb << 10
			case "MemAvailable":
				h.MemAvailable = kb << 10
			}
		}
	}
	if raw, err := os.ReadFile("/proc/loadavg"); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 0 {
			h.Load1, _ = strconv.ParseFloat(fields[0], 64)
		}
	}
	if path != "" {
		var st unix.Statfs_t
		for dir := path; ; dir = filepath.Dir(dir) {
			if err := unix.Statfs(dir, &st); err == nil {
				h.DiskTotal = int64(st.Blocks) * int64(st.Bsize)
				h.DiskFree = int64(st.Bavail) * int64(st.Bsize)
				break
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return h, nil
}

func defaultHostProbe() hostProbe { return linuxHostProbe{} }

const offloadAffinitySupported = true

// processRusage reads the reaped child's rusage: peak RSS (KiB on Linux) and
// block I/O (512-byte units), covering every descendant the child reaped.
func processRusage(state *os.ProcessState) (rss, read, write int64, ok bool) {
	ru, isRU := state.SysUsage().(*syscall.Rusage)
	if !isRU || ru == nil {
		return 0, 0, 0, false
	}
	return ru.Maxrss * 1024, ru.Inblock * 512, ru.Oublock * 512, true
}
