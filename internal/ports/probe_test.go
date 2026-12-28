package ports

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

type probeServer struct {
	address string // "4 any", "4 loop", "6 any", "6 loop", "both"
	option  string // "", "addr", "port"
}

func (p probeServer) start(name string, port int) (net.Listener, int, error) {
	w := way{family: syscall.AF_INET, kind: syscall.SOCK_STREAM, loopback: strings.HasSuffix(p.address, "loop"), reuse: p.option == "addr", both: p.address == "both"}
	if !strings.HasPrefix(p.address, "4") {
		w.family = syscall.AF_INET6
	}
	fd, bound, err := openSocket(w.family, w.kind, func(fd int) (int, error) {
		if p.option == "port" {
			reusePort := 0x200
			if runtime.GOOS == "linux" {
				reusePort = 15
			}
			if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, reusePort, 1); err != nil {
				return 0, err
			}
		}

		return w.bindSocket(fd, port)
	})
	if err != nil {
		return nil, 0, err
	}
	if err := syscall.Listen(fd, 128); err != nil {
		_ = syscall.Close(fd)

		return nil, 0, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, 0, err
	}
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(c, name)
			c.Close()
		}
	}()

	return listener, bound, nil
}

func ask(address string) string {
	count := map[string]int{}
	for range 40 {
		c, err := net.DialTimeout("tcp", address, 5*time.Second)
		if err != nil {
			count["refused"]++

			continue
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 16)
		n, _ := c.Read(b)
		count[string(b[:n])]++
		c.Close()
	}

	return fmt.Sprint(count)
}

func TestProbePairs(t *testing.T) {
	s := func(a, o string) probeServer { return probeServer{a, o} }
	for _, pair := range [][2]probeServer{
		{s("4 loop", "port"), s("4 loop", "port")},
		{s("4 loop", "port"), s("4 any", "port")},
		{s("4 any", "port"), s("4 any", "port")},
		{s("4 any", ""), s("6 any", "")},
		{s("4 any", ""), s("both", "")},
		{s("4 any", "addr"), s("both", "addr")},
		{s("4 any", "addr"), s("4 any", "addr")},
		{s("4 any", "addr"), s("4 loop", "addr")},
		{s("4 loop", "addr"), s("4 loop", "addr")},
		{s("4 loop", "addr"), s("4 any", "addr")},
		{s("4 loop", "addr"), s("both", "addr")},
		{s("4 loop", "addr"), s("6 loop", "addr")},
		{s("6 loop", "addr"), s("both", "addr")},
		{s("6 loop", "addr"), s("4 loop", "addr")},
		{s("both", "addr"), s("4 loop", "addr")},
		{s("both", "addr"), s("4 any", "addr")},
		{s("both", "addr"), s("both", "addr")},
	} {
		stranger, port, err := pair[0].start("stranger", 0)
		if err != nil {
			t.Logf("PAIR %v: stranger: %v", pair, err)

			continue
		}
		check, _, err := pair[1].start("check", port)
		if err != nil {
			t.Logf("PAIR stranger %q, check %q: check: %v", pair[0], pair[1], err)
			stranger.Close()

			continue
		}
		t.Logf("PAIR stranger %q, check %q: BOTH RUN: 127.0.0.1 %s, ::1 %s", pair[0], pair[1], ask(fmt.Sprintf("127.0.0.1:%d", port)), ask(fmt.Sprintf("[::1]:%d", port)))
		stranger.Close()
		check.Close()
	}
}

func TestProbeFaults(t *testing.T) {
	source, err := os.ReadFile("free.go")
	if err != nil {
		t.Fatal(err)
	}
	const fork = "\tsyscall.ForkLock.RLock()\n\tdefer syscall.ForkLock.RUnlock()\n"
	for name, change := range map[string][2]string{
		"none":           {"", ""},
		"only 127.0.0.1": {"SockaddrInet4{Port: port}", "SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}"},
		"only ::1":       {"SockaddrInet6{Port: port}", "SockaddrInet6{Port: port, Addr: [16]byte{15: 1}}"},
		"no IPv6":        {"{syscall.AF_INET, syscall.AF_INET6}", "{syscall.AF_INET}"},
		"no ForkLock":    {fork, ""},
	} {
		module := t.TempDir()
		if out, err := exec.Command("cp", "-R", "../../go.mod", "../../go.sum", "../../internal", module).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		folder := filepath.Join(module, "internal", "ports")
		changed := strings.Replace(string(source), change[0], change[1], 1)
		if name != "none" && changed == string(source) {
			t.Fatal(name)
		}
		if err := os.WriteFile(filepath.Join(folder, "free.go"), []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(folder, "probe_test.go"))
		cmd := exec.CommandContext(t.Context(), "go", "test", "-race", "-count=1", "-timeout", "90s", "-v", ".")
		cmd.Dir = folder
		out, _ := cmd.CombinedOutput()
		var kept []string
		for line := range strings.Lines(string(out)) {
			if strings.HasPrefix(line, "--- FAIL") || strings.Contains(line, "inherited a socket") || strings.Contains(line, "left out") || strings.Contains(line, "Inherits") || strings.HasPrefix(line, "ok") {
				kept = append(kept, line)
			}
		}
		t.Logf("FAULT %s:\n%s", name, strings.Join(kept, ""))
	}

	t.Error("PROBE: fails on purpose, so that the log is shown")
}
