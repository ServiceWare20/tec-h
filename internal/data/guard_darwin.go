//go:build darwin

package data

import (
	"bytes"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const szomb = 5 // p_stat of a zombie (sys/proc.h SZOMB)

// commName is P_comm up to its first NUL: the kernel leaves stale bytes after it (qa-S2-r3 #1).
func commName(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// kinfoProcs reads pid, ppid, pgid, uid, zombie state and start of every process with one in-process sysctl,
// far cheaper than `ps` (plan 2.3 fallback, G6). Start is cut to seconds, as `ps lstart` prints it.
func kinfoProcs() (map[int]Proc, error) {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make(map[int]Proc, len(ks))
	for _, k := range ks {
		stat := "S"
		if k.Proc.P_stat == szomb {
			stat = "Z"
		}
		pid := int(k.Proc.P_pid)
		out[pid] = Proc{PID: pid, PPID: int(k.Eproc.Ppid), PGID: int(k.Eproc.Pgid), UID: int(k.Eproc.Ucred.Uid), Stat: stat,
			Start: time.Unix(k.Proc.P_starttime.Sec, 0), Comm: commName(k.Proc.P_comm[:])}
	}
	return out, nil
}

// t3Monitors lists T3's own resource monitors: this user's t3-resource-monitor processes whose parent is a T3
// server. Their parent is the root to watch and their path the binary to start, so a T3 update moves both.
// Another tec-h's copy (its parent is that tec-h) is never one: two tec-h windows each run a copy.
func t3Monitors() []t3Mon {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	starts := make(map[int]time.Time, len(ks))
	for _, k := range ks {
		starts[int(k.Proc.P_pid)] = time.Unix(k.Proc.P_starttime.Sec, 0)
	}
	uid := os.Getuid()
	var out []t3Mon
	for _, k := range ks {
		comm := commName(k.Proc.P_comm[:])
		ppid := int(k.Eproc.Ppid)
		if !strings.HasPrefix(comm, "t3-resource-mon") || int(k.Eproc.Ucred.Uid) != uid {
			continue
		}
		exe, _, _ := procArgs(int(k.Proc.P_pid))
		if _, parent, _ := procArgs(ppid); strings.HasSuffix(exe, "/t3-resource-monitor") && isT3Server(parent) {
			out = append(out, t3Mon{ppid, starts[ppid], exe})
		}
	}
	return out
}

// procArgs returns a process's executable path, its argv joined by spaces and its environment, read in-process
// from kern.procargs2 (parseProcArgs).
func procArgs(pid int) (exe, args string, env []string) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", "", nil
	}
	return parseProcArgs(b)
}
