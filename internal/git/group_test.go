package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// recorder stands in for kill in every test of a refusal, so that nothing real
// is signalled, also when the refusal is broken. It says that the group is gone,
// which is what a refusal must never be taken for.
type recorder struct{ sent []string }

func (r *recorder) kill(pid int, signal syscall.Signal) error {
	r.sent = append(r.sent, fmt.Sprintf("%d %d", pid, signal))

	return syscall.ESRCH
}

// unsafeGroups are the numbers that no signal may go to.
func unsafeGroups() []int {
	return []int{1, 0, -1, -7, syscall.Getpgrp()}
}

func TestUnsafeGroupIsRefused(t *testing.T) {
	t.Parallel()

	for _, id := range unsafeGroups() {
		record := &recorder{}

		err := grouper{kill: record.kill}.stop(id, 0, nil)
		if !errors.Is(err, ErrStillRunning) || len(record.sent) != 0 {
			t.Errorf("group %d: error = %v, sent %q, want ErrStillRunning and nothing sent", id, err, record.sent)

			continue
		}

		for _, want := range []string{fmt.Sprintf("had the number %d,", id), "fault in womm", "please report it"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("group %d: error = %v, want it to contain %q", id, err, want)
			}
		}
	}

	record := &recorder{}
	if err := (grouper{kill: record.kill}).stop(2, 0, nil); err != nil || !slices.Equal(record.sent, []string{"-2 15"}) {
		t.Errorf("group 2: error = %v, sent %q, want one request to end", err, record.sent)
	}
}

// Git's own group is made to look like womm's here.
func TestGitThatWasNotSignalledIsNoSuccess(t *testing.T) {
	t.Parallel()

	for name, script := range map[string]string{
		"git ended first": "echo $$ >&3; echo done",
		"git still runs":  "echo $$ >&3; forever",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			record, own := &recorder{}, make(chan int, 1)
			git := newStandIn(t, script)
			git.Git.group = grouper{kill: record.kill, limit: time.Millisecond, own: func() int { return <-own }}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			got, pids := git.background(ctx, t, false)

			runs := strings.HasSuffix(script, "forever")
			if runs {
				cancel()
			}

			own <- pids[0]

			git.wait(got)
			assertMissing(t, git.marker, "Run waited for a git that was sent no signal")

			if !errors.Is(got.err, ErrStillRunning) || errors.Is(got.err, ErrStopped) != runs || len(record.sent) != 0 {
				t.Errorf("error = %v, sent %q, want ErrStillRunning and nothing sent", got.err, record.sent)
			}
		})
	}
}

func TestKillGroupRefusesUnsafeGroups(t *testing.T) {
	t.Parallel()

	record := &recorder{}

	for _, id := range unsafeGroups() {
		if err := killGroup(record.kill, id); err == nil || errors.Is(err, syscall.ESRCH) || len(record.sent) != 0 {
			t.Errorf("group %d: error = %v, sent %q, want a refusal and nothing sent", id, err, record.sent)
		}

		record.sent = nil
	}

	if err := killGroup(record.kill, 2); !errors.Is(err, syscall.ESRCH) || !slices.Equal(record.sent, []string{"-2 9"}) {
		t.Errorf("group 2: error = %v, sent %q, want one kill", err, record.sent)
	}
}
