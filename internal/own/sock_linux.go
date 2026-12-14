package own

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// peerUID is the uid of the process at the other end of a unix socket, -1 when unknown.
func peerUID(fd int) int {
	c, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return -1
	}
	return int(c.Uid)
}

// childPIDs lists the live processes whose parent is ppid (field 4 of /proc/<pid>/stat).
func childPIDs(ppid int) []int {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	var out []int
	for _, p := range stats {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		i := strings.LastIndex(string(b), ") ") // the name may hold spaces and ")"; it ends at the last ") "
		if i < 0 {
			continue
		}
		if f := strings.Fields(string(b)[i+2:]); len(f) > 1 && f[1] == strconv.Itoa(ppid) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
			out = append(out, pid)
		}
	}
	return out
}

func fsType(path string) (string, int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return "", 0, err
	}
	return "", int64(uint32(s.Type)), nil
}
