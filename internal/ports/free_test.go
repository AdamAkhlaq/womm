package ports

import (
	"errors"
	"fmt"
	"net"
	"runtime"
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
	return openSocket(w.family, w.kind, func(fd int) (int, error) { return w.bindSocket(fd, port) })
}

func (w way) bindSocket(fd, port int) (int, error) {
	if w.reuse {
		if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
			return 0, err
		}
	}

	if w.family == syscall.AF_INET {
		inet4 := &syscall.SockaddrInet4{Port: port}
		if w.loopback {
			inet4.Addr = [4]byte{127, 0, 0, 1}
		}

		return bindSocket(fd, inet4)
	}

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

	return bindSocket(fd, inet6)
}

// openSocket returns a new socket that bind has bound, and its port.
func openSocket(family, kind int, bind func(fd int) (int, error)) (fd, port int, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	fd, err = syscall.Socket(family, kind, 0)
	if err != nil {
		return -1, 0, err
	}

	syscall.CloseOnExec(fd)

	port, err = bind(fd)
	if err != nil {
		_ = syscall.Close(fd)

		return -1, 0, err
	}

	return fd, port, nil
}

func bindSocket(fd int, address syscall.Sockaddr) (port int, err error) {
	err = syscall.Bind(fd, address)
	if err != nil {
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

// The other holders use every address or the usual loopback one. A test of a port
// that covered only the loopback address would find all of those and miss this.
func TestPortBoundOnAnotherAddressIsNotHandedOut(t *testing.T) {
	t.Parallel()

	held := 0

	for _, address := range otherAddresses(t) {
		fd, port, err := bindTo(address)
		// An interface can go at any moment. Linux then says ENODEV or
		// EADDRNOTAVAIL, and macOS EADDRNOTAVAIL.
		if errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.EAFNOSUPPORT) {
			t.Logf("%s is left out, because it cannot be bound: %v", address, err)

			continue
		}

		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}

		assertBusy(t, port)

		_ = syscall.Close(fd)
		held++
	}

	if held == 0 {
		t.Skip("this machine has no address other than 127.0.0.1 and ::1")
	}
}

// otherAddresses returns the addresses of this machine without 127.0.0.1 and
// ::1. On Linux 127.0.0.2 is always one of them.
func otherAddresses(t *testing.T) []*net.TCPAddr {
	t.Helper()

	var addresses []*net.TCPAddr
	if runtime.GOOS == "linux" {
		addresses = append(addresses, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)})
	}

	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}

	for i := range interfaces {
		// The interface may have gone since it was listed.
		found, err := interfaces[i].Addrs()
		if err != nil {
			continue
		}

		for _, address := range found {
			network, ok := address.(*net.IPNet)
			if !ok || network.IP.Equal(net.IPv4(127, 0, 0, 1)) || network.IP.Equal(net.IPv6loopback) {
				continue
			}

			other := &net.TCPAddr{IP: network.IP}
			if network.IP.IsLinkLocalUnicast() && network.IP.To4() == nil {
				other.Zone = interfaces[i].Name
			}

			addresses = append(addresses, other)
		}
	}

	return addresses
}

// bindTo binds a TCP port that the system picks, on one address, and does not
// listen.
func bindTo(address *net.TCPAddr) (fd, port int, err error) {
	if ip := address.IP.To4(); ip != nil {
		return openSocket(syscall.AF_INET, syscall.SOCK_STREAM, func(fd int) (int, error) {
			return bindSocket(fd, &syscall.SockaddrInet4{Addr: [4]byte(ip)})
		})
	}

	inet6 := &syscall.SockaddrInet6{Addr: [16]byte(address.IP.To16())}

	if address.Zone != "" {
		found, err := net.InterfaceByName(address.Zone)
		if err != nil {
			return -1, 0, syscall.EADDRNOTAVAIL
		}

		inet6.ZoneId = uint32(found.Index) //nolint:gosec // The index of an interface is small and positive.
	}

	return openSocket(syscall.AF_INET6, syscall.SOCK_STREAM, func(fd int) (int, error) {
		return bindSocket(fd, inet6)
	})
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

	const (
		attempts = 100
		allowed  = 5
	)

	var failures []error

	// Any program on the machine, such as another copy of these tests, may use a
	// port just after it was reserved. With 12 copies running that happened to 1
	// reservation in 3600, so more than a few failures have another cause.
	for range attempts {
		reservation, err := Reserve(folder, []string{"app", "db", "mail"})
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { release(t, reservation) })

		if err := bindAll(t, usable, reservation.Ports()); err != nil {
			failures = append(failures, err)
		}
	}

	if len(failures) > allowed {
		t.Errorf("%d of %d reservations had a port that could not be bound, want at most %d. The first failure was: %v", len(failures), attempts, allowed, failures[0])
	}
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

func TestNoProcessInheritsASocket(t *testing.T) {
	t.Parallel()

	output, err := helperCommand(t, roleStart, "").Output()
	if err != nil {
		t.Fatal(err)
	}

	if got, want := string(output), "0 of 100 inherited a socket\n"; got != want {
		t.Errorf("of the processes started while ports were tested, %q, want %q", got, want)
	}
}
