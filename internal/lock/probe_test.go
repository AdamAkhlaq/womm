package lock

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
)

func TestProbe(t *testing.T) {
	setlk, getlk := 90, 92
	if runtime.GOOS == "linux" {
		setlk, getlk = 37, 36
	}

	sh := func(script string, args ...string) {
		out, err := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...).CombinedOutput()
		t.Logf("$ %s (err %v)\n%s", script, err, out)
	}
	sh(`uname -a; if command -v xcrun; then grep -n OFD "$(xcrun --show-sdk-path)/usr/include/sys/fcntl.h"; man 2 fcntl | col -b | grep -n -i -E 'OFD|open file description'; fi; true`)

	// Open file description locks, with the length carrying a process id.
	path := lockPath(t)
	open := func() uintptr {
		fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		return uintptr(fd)
	}
	a, b := open(), open()
	lk := func(kind int16, n int) *syscall.Flock_t { return &syscall.Flock_t{Type: kind, Len: int64(n)} }
	t.Logf("OFD set a: %v", syscall.FcntlFlock(a, setlk, lk(syscall.F_WRLCK, os.Getpid())))
	t.Logf("OFD set b while a holds: %v", syscall.FcntlFlock(b, setlk, lk(syscall.F_WRLCK, 7)))
	q := lk(syscall.F_WRLCK, 0)
	err := syscall.FcntlFlock(b, getlk, q)
	t.Logf("OFD get b: %v type=%d len=%d pid=%d (this process is %d)", err, q.Type, q.Len, q.Pid, os.Getpid())
	t.Logf("flock on b while a holds an OFD lock: %v", syscall.Flock(int(b), syscall.LOCK_EX|syscall.LOCK_NB))
	_ = syscall.Flock(int(b), syscall.LOCK_UN)
	c := open()
	_ = syscall.Close(int(c))
	t.Logf("OFD set b after an unrelated descriptor closed: %v", syscall.FcntlFlock(b, setlk, lk(syscall.F_WRLCK, 7)))
	_ = syscall.Close(int(a))
	t.Logf("OFD set b after a closed: %v", syscall.FcntlFlock(b, setlk, lk(syscall.F_WRLCK, 7)))
	_ = syscall.Close(int(b))

	// Who holds a flock lock?
	held := lockPath(t)
	holder := startHelper(t, roleHold, held)
	holder.expect(sayAcquired)
	fd, _ := syscall.Open(held, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	q = lk(syscall.F_WRLCK, 0)
	err = syscall.FcntlFlock(uintptr(fd), syscall.F_GETLK, q)
	t.Logf("F_GETLK on a flock lock of process %d: %v type=%d pid=%d", holder.cmd.Process.Pid, err, q.Type, q.Pid)
	_ = syscall.Close(fd)
	sh(`command -v lsof && lsof "$1"; true`, held)

	fmt.Println("probe done")
	t.Error("PROBE: fails on purpose, so that the log is shown")
}
