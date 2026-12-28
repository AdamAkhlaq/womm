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

// stop asks a process group to end and kills it after the grace period, or as
// soon as now is closed. It returns at once when the group is already empty. An
// error means that the group was never seen empty, so a process may still be
// running.
func (g grouper) stop(id int, grace time.Duration, now <-chan struct{}) error {
	if err := g.kill(-id, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return nil
	}

	const onlyLook = syscall.Signal(0)
	if err := g.untilGone(id, onlyLook, grace, now); errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// The signal is repeated because a process can start another one while the
	// group is being killed.
	err := g.untilGone(id, syscall.SIGKILL, g.limit, nil)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// A process that has ended but was never waited for still counts as a member.
	// Linux accepts signals for it and macOS answers EPERM, so neither answer
	// tells it from one that is running.
	problem := fmt.Errorf(`process group %d was not empty after womm tried to kill it, so something the command started may still be running, perhaps as another user. Find it with "ps -A -o pgid,pid,stat,user,command" and stop it by hand. If its state there is Z, it has ended and nothing has cleared it away. This happens in a container whose first process does not do so: start the container with one that does, such as with Docker's --init, or change the command so that it leaves no process behind`, id)
	if err != nil {
		return fmt.Errorf("%w: %w", problem, err)
	}

	return problem
}

// untilGone sends a signal to a group until the group is empty, the limit has
// passed or enough is closed, and returns what the last attempt returned: ESRCH
// for an empty group.
func (g grouper) untilGone(id int, signal syscall.Signal, limit time.Duration, enough <-chan struct{}) error {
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
		case <-enough:
			return err
		case <-tick.C:
		}
	}
}
