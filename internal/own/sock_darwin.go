package own

import "golang.org/x/sys/unix"

// peerUID is the uid of the process at the other end of a unix socket, -1 when unknown.
func peerUID(fd int) int {
	x, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return -1
	}
	return int(x.Uid)
}

// childPIDs lists the live processes whose parent is ppid.
func childPIDs(ppid int) []int {
	ps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	var out []int
	for _, p := range ps {
		if int(p.Eproc.Ppid) == ppid {
			out = append(out, int(p.Proc.P_pid))
		}
	}
	return out
}

func fsType(path string) (string, int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return "", 0, err
	}
	return unix.ByteSliceToString(s.Fstypename[:]), 0, nil
}
