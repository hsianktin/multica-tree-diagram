package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"sync"
)

// machineIDPaths are read in order; the first non-empty one identifies the
// host. Every daemon on one machine reads the same file, which is what lets
// the server show one host however many daemons run there.
var machineIDPaths = []string{"/etc/machine-id", "/var/lib/dbus/machine-id"}

var (
	machineIDOnce  sync.Once
	machineIDValue string
)

// hostMachineID returns a stable, non-reversible id for this machine, or ""
// when the OS exposes none. The raw machine-id is treated as confidential
// (machine-id(5)), so only a salted hash leaves the host.
func hostMachineID() string {
	machineIDOnce.Do(func() { machineIDValue = machineIDFrom(machineIDPaths) })
	return machineIDValue
}

func machineIDFrom(paths []string) string {
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if id := strings.TrimSpace(string(raw)); id != "" {
			sum := sha256.Sum256([]byte("multica-compute-host:" + id))
			return hex.EncodeToString(sum[:])[:32]
		}
	}
	return ""
}
