package ports

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"
)

// way is one way in which a program can bind a port.
type way struct {
	family int
	kind   int
	// loopback is false for every address.
	loopback bool
	// reuse sets SO_REUSEADDR, as most servers do.
	reuse bool
	// both lets an IPv6 socket take IPv4 as well, as Go and Node do by default.
	both bool
}

func (w way) String() string {
	name := "tcp"
	if w.kind == syscall.SOCK_DGRAM {
		name = "udp"
	}

	switch {
	case w.both:
		name += "6 and " + name + "4"
	case w.family == syscall.AF_INET6:
		name += "6"
	default:
		name += "4"
	}

	if w.loopback {
		name += " on loopback"
	}

	if w.reuse {
		name += " with reuse"
	}

	return name
}

// ways returns every way that this machine has.
func ways(t *testing.T) []way {
	t.Helper()

	var all []way

	for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
		for _, reuse := range []bool{false, true} {
			all = append(
				all,
				way{family: syscall.AF_INET, kind: kind, reuse: reuse},
				way{family: syscall.AF_INET, kind: kind, reuse: reuse, loopback: true},
				way{family: syscall.AF_INET6, kind: kind, reuse: reuse},
				way{family: syscall.AF_INET6, kind: kind, reuse: reuse, loopback: true},
				way{family: syscall.AF_INET6, kind: kind, reuse: reuse, both: true},
			)
		}
	}

	var usable []way

	for _, candidate := range all {
		fd, _, err := candidate.bind(0)
		if candidate.family == syscall.AF_INET6 && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
			t.Logf("%s is left out, because this machine does not have it", candidate)

			continue
		}

		if err != nil {
			t.Fatalf("%s: %v", candidate, err)
		}

		_ = syscall.Close(fd)

		usable = append(usable, candidate)
	}

	return usable
}

// bind returns an open socket and its port, which the system picks if it is 0.
func (w way) bind(port int) (fd, bound int, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	fd, err = syscall.Socket(w.family, w.kind, 0)
	if err != nil {
		return -1, 0, err
	}

	syscall.CloseOnExec(fd)

	bound, err = w.bindSocket(fd, port)
	if err != nil {
		_ = syscall.Close(fd)

		return -1, 0, err
	}

	return fd, bound, nil
}

func (w way) bindSocket(fd, port int) (int, error) {
	if w.reuse {
		if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
			return 0, err
		}
	}

	var address syscall.Sockaddr

	if w.family == syscall.AF_INET {
		inet4 := &syscall.SockaddrInet4{Port: port}
		if w.loopback {
			inet4.Addr = [4]byte{127, 0, 0, 1}
		}

		address = inet4
	} else {
		only := 1
		if w.both {
			only = 0
		}

		if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, only); err != nil {
			return 0, err
		}

		inet6 := &syscall.SockaddrInet6{Port: port}
		if w.loopback {
			inet6.Addr[15] = 1
		}

		address = inet6
	}

	if err := syscall.Bind(fd, address); err != nil {
		return 0, err
	}

	name, err := syscall.Getsockname(fd)
	if err != nil {
		return 0, err
	}

	switch name := name.(type) {
	case *syscall.SockaddrInet4:
		return name.Port, nil
	case *syscall.SockaddrInet6:
		return name.Port, nil
	default:
		return 0, fmt.Errorf("the socket has the unexpected address %v", name)
	}
}

func assertBusy(t *testing.T, port int) {
	t.Helper()

	reservation, err := reserve(t.TempDir(), []string{"app"}, []int{port}, isFree)
	if err == nil {
		release(t, reservation)
	}

	if !errors.Is(err, ErrNoFreePort) {
		t.Errorf("port %d is in use, but the outcome was %v, want %v", port, err, ErrNoFreePort)
	}
}

func TestBoundPortIsNotHandedOut(t *testing.T) {
	t.Parallel()

	for _, holder := range ways(t) {
		t.Run(holder.String(), func(t *testing.T) {
			t.Parallel()

			fd, port, err := holder.bind(0)
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = syscall.Close(fd) }()

			assertBusy(t, port)
		})
	}
}

func TestPortOfAConnectionIsNotHandedOut(t *testing.T) {
	t.Parallel()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = listener.Close() }()

	assertBusy(t, portOf(t, listener.Addr()))

	client, err := new(net.Dialer).DialContext(t.Context(), "tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = client.Close() }()

	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = server.Close() }()

	// The server has stopped listening and still serves one client.
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	assertBusy(t, portOf(t, server.LocalAddr()))
	assertBusy(t, portOf(t, client.LocalAddr()))
}

func portOf(t *testing.T, address net.Addr) int {
	t.Helper()

	tcp, ok := address.(*net.TCPAddr)
	if !ok {
		t.Fatalf("%v is not a TCP address", address)
	}

	return tcp.Port
}

func TestReservedPortsCanBeBoundAtOnce(t *testing.T) {
	t.Parallel()

	usable := ways(t)
	folder := t.TempDir()

	var err error

	// Any program on the machine, such as another copy of these tests, may use a
	// port just after it was reserved. That cannot explain a hundred failures, each
	// with ports of its own.
	for range 100 {
		reservation, failure := Reserve(folder, []string{"app", "db", "mail"})
		if failure != nil {
			t.Fatal(failure)
		}

		t.Cleanup(func() { release(t, reservation) })

		err = bindAll(t, usable, reservation.Ports())
		if err == nil {
			return
		}
	}

	t.Errorf("no reservation had only ports that could be bound. The last failure was: %v", err)
}

func bindAll(t *testing.T, usable []way, ports map[string]int) error {
	t.Helper()

	for _, port := range ports {
		for _, server := range usable {
			fd, _, err := server.bind(port)
			if err != nil {
				return fmt.Errorf("%s on port %d: %w", server, port, err)
			}

			_ = syscall.Close(fd)
		}

		listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return err
		}

		_ = listener.Close()
	}

	return nil
}

func TestJudge(t *testing.T) {
	t.Parallel()

	const v4, v6 = syscall.AF_INET, syscall.AF_INET6

	for _, test := range []struct {
		family int
		err    error
		free   bool
		fails  bool
	}{
		{family: v4, free: true},
		{family: v6, free: true},
		{family: v4, err: syscall.EADDRINUSE},
		{family: v6, err: syscall.EADDRINUSE},
		{family: v6, err: syscall.EAFNOSUPPORT, free: true},
		{family: v4, err: syscall.EAFNOSUPPORT, fails: true},
		{family: v4, err: syscall.EACCES, fails: true},
		{family: v6, err: syscall.EPERM, fails: true},
		{family: v4, err: syscall.EMFILE, fails: true},
	} {
		free, err := judge(test.family, test.err)
		if free != test.free || (err != nil) != test.fails || (test.fails && !errors.Is(err, test.err)) {
			t.Errorf("%v in family %d gave %v and the error %v, want %v and an error: %v", test.err, test.family, free, err, test.free, test.fails)
		}
	}
}

func TestPortThatCannotBeTestedIsAnError(t *testing.T) {
	t.Parallel()

	// No system has this port, so the attempt fails for a reason other than that
	// the port is in use.
	free, err := isFree(1 << 16)
	if free || err == nil || !strings.Contains(err.Error(), "could not be tested") {
		t.Errorf("got %v and the error %v, want an error", free, err)
	}
}
