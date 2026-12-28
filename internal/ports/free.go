package ports

import (
	"errors"
	"fmt"
	"syscall"
)

// isFree says whether a server could bind the port now, on any address, over TCP
// or UDP and with IPv4 or IPv6.
func isFree(port int) (bool, error) {
	for _, family := range []int{syscall.AF_INET, syscall.AF_INET6} {
		for _, kind := range []int{syscall.SOCK_STREAM, syscall.SOCK_DGRAM} {
			free, err := judge(family, bindAndClose(family, kind, port))
			if err != nil {
				return false, fmt.Errorf("port %d could not be tested: %w. Check that this machine lets your programs open network ports and that few files are open, and try again", port, err)
			}

			if !free {
				return false, nil
			}
		}
	}

	return true, nil
}

// judge says what the outcome of an attempt to bind a port means.
func judge(family int, err error) (free bool, unexpected error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EADDRINUSE):
		return false, nil
	case family == syscall.AF_INET6 && errors.Is(err, syscall.EAFNOSUPPORT):
		// Without IPv6 on the machine, nothing can use the port over it.
		return true, nil
	default:
		return false, err
	}
}

// bindAndClose binds a port on every address of one family. It differs from
// net.Listen in two ways. It does not set SO_REUSEADDR, with which the system can
// allow the bind although another socket uses the port. And it does not listen,
// for which a firewall on macOS may ask the user's permission.
func bindAndClose(family, kind, port int) error {
	// While this is held Go starts no process, so none gets a copy of the socket
	// that would keep the port in use after the close.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	fd, err := syscall.Socket(family, kind, 0)
	if err != nil {
		return err
	}

	defer func() { _ = syscall.Close(fd) }()

	if family == syscall.AF_INET {
		return syscall.Bind(fd, &syscall.SockaddrInet4{Port: port})
	}

	// IPv4 has a test of its own.
	if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 1); err != nil {
		return err
	}

	return syscall.Bind(fd, &syscall.SockaddrInet6{Port: port})
}
