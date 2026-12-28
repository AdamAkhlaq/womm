// Package ports reserves free port numbers for a run. A reservation is a lock on
// one file for each number, so it excludes every other run by the same user and
// ends when the process that made it does.
package ports

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"strconv"

	"github.com/AdamAkhlaq/womm/internal/lock"
)

// These numbers lie below the ranges from which Linux and macOS, as they are set
// up by default, take ports for outgoing connections. Lock files are never
// deleted, so the size of the range also limits how many there can ever be.
const (
	firstPort = 23000
	lastPort  = 23999
)

// ErrNoFreePort means that every port womm may use was tried once, and each was
// in use or reserved.
var ErrNoFreePort = fmt.Errorf("every port from %d to %d is in use by another program or reserved by a womm run. Stop programs and runs that you no longer need, or list fewer ports in womm.yml, and try again", firstPort, lastPort)

// Reservation holds the ports of one run until Release is called or this process
// ends. Losing the last reference to it does not end it.
type Reservation struct {
	ports map[string]int
	locks []*lock.Lock
}

// Reserve reserves a different free port for each name. The folder, given by its
// absolute path, must exist and is where the lock files are kept. No names give
// an empty reservation.
//
// After an error nothing is reserved. The error is ErrNoFreePort if no port was
// left to try.
//
// Nothing stops another program from taking a reserved port before the run uses
// it.
func Reserve(dir string, names []string) (*Reservation, error) {
	return reserve(dir, names, candidates(), isFree)
}

// Ports returns the number reserved for each name.
func (r *Reservation) Ports() map[string]int {
	return maps.Clone(r.ports)
}

// Release ends the reservation of every port, even if one of them fails. Further
// calls do nothing and return the same result as the first.
//
// A port that could not be released may stay reserved until this process ends.
func (r *Reservation) Release() error {
	failures := make([]error, len(r.locks))
	for i, held := range r.locks {
		failures[i] = held.Release()
	}

	return errors.Join(failures...)
}

// candidates returns every port womm may use in a random order. Runs that start
// together then seldom try the same one, and a port that was just released, which
// a leftover of the last run may still want, is seldom the next to be used.
func candidates() []int {
	numbers := rand.Perm(lastPort - firstPort + 1) //nolint:gosec // The order is no secret.
	for i := range numbers {
		numbers[i] += firstPort
	}

	return numbers
}

func reserve(dir string, names []string, untried []int, free func(port int) (bool, error)) (*Reservation, error) {
	reservation := &Reservation{ports: make(map[string]int, len(names))}

	for _, name := range names {
		if _, repeated := reservation.ports[name]; repeated {
			return nil, fmt.Errorf("womm could not reserve ports, because the name %q is listed twice. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", name)
		}

		reservation.ports[name] = 0
	}

	for _, name := range names {
		var err error

		untried, err = reservation.add(dir, name, untried, free)
		if err != nil {
			err = fmt.Errorf("womm could not reserve a port for %q: %w", name, err)

			return nil, errors.Join(err, reservation.Release())
		}
	}

	return reservation, nil
}

// add reserves the first port that can be had and returns those after it.
func (r *Reservation) add(dir, name string, untried []int, free func(port int) (bool, error)) ([]int, error) {
	for i, port := range untried {
		held, err := lock.Acquire(filepath.Join(dir, strconv.Itoa(port)))
		if _, reserved := errors.AsType[*lock.HeldError](err); reserved {
			continue
		}

		if err != nil {
			return nil, err
		}

		// The lock comes first, so that womm never binds a port that another run
		// has reserved, not even for an instant.
		usable, err := free(port)
		if err == nil && usable {
			r.ports[name] = port
			r.locks = append(r.locks, held)

			return untried[i+1:], nil
		}

		err = errors.Join(err, held.Release())
		if err != nil {
			return nil, err
		}
	}

	return nil, ErrNoFreePort
}
