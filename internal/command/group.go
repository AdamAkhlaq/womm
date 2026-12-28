package command

import (
	"errors"
	"fmt"
	"syscall"
	"time"
)

// groupPoll is the time between two looks at a process group. Only the main
// process is a child of womm, so nothing announces the end of the others.
const groupPoll = 5 * time.Millisecond

type grouper struct {
	kill func(pid int, signal syscall.Signal) error
	// limit is how long to wait for killed processes to disappear.
	limit time.Duration
}

// stop asks a process group to end and kills it after the grace period. It
// returns at once when the group is already empty. An error means that a process
// may still be running.
func (g grouper) stop(id int, grace time.Duration) error {
	if err := g.kill(-id, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return nil
	}

	const onlyLook = syscall.Signal(0)
	if err := g.untilGone(id, onlyLook, grace); errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// The signal is repeated because a process can start another one while the
	// group is being killed.
	err := g.untilGone(id, syscall.SIGKILL, g.limit)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}

	return fmt.Errorf(`could not stop process group %d, so something the command started may still be running, perhaps as another user. Find it with "ps -A -o pgid,pid,user,command" and stop it by hand: %w`, id, err)
}

// untilGone sends a signal to a group until the group is empty or the limit has
// passed, and returns what the last attempt returned: ESRCH for an empty group.
func (g grouper) untilGone(id int, signal syscall.Signal, limit time.Duration) error {
	deadline := time.After(limit)
	tick := time.NewTicker(groupPoll)
	defer tick.Stop()

	for {
		err := g.kill(-id, signal)
		if errors.Is(err, syscall.ESRCH) {
			return err
		}

		select {
		case <-deadline:
			return err
		case <-tick.C:
		}
	}
}
