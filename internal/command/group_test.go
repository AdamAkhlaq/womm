package command

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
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
	return []int{1, 0, -1, -7, syscall.Getpgrp(), math.MaxInt32 + 1, 1<<32 + 1, 1<<32 + 7}
}

func TestUnsafeGroupIsRefused(t *testing.T) {
	t.Parallel()

	for _, id := range unsafeGroups() {
		record := &recorder{}
		err := grouper{kill: record.kill}.stop(id, 0, nil)
		if !errors.Is(err, errNotSignalled) || !errors.Is(err, ErrStillRunning) || len(record.sent) != 0 {
			t.Errorf("group %d: error = %v, sent %q, want a refusal and nothing sent", id, err, record.sent)

			continue
		}
		for _, want := range []string{fmt.Sprintf("had the number %d,", id), `"ps -A -o pgid,pid,stat,user,command"`, "fault in womm", "report it at https://github.com/AdamAkhlaq/womm/issues"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("group %d: error = %v, want it to contain %q", id, err, want)
			}
		}
	}

	for _, id := range []int{2, math.MaxInt32} {
		record := &recorder{}
		group := grouper{kill: record.kill, own: func() int { return 99 }}
		if err := group.stop(id, 0, nil); err != nil || !slices.Equal(record.sent, []string{fmt.Sprintf("%d 15", -id)}) {
			t.Errorf("group %d: error = %v, sent %q, want one request to end", id, err, record.sent)
		}
	}
}

// The command's own group is made to look like womm's here.
func TestCommandThatWasNotSignalledIsNotAPass(t *testing.T) {
	t.Parallel()

	for _, ends := range []bool{true, false} {
		t.Run(fmt.Sprintf("command ended first: %t", ends), func(t *testing.T) {
			t.Parallel()
			started := newPipe(t)
			text := "echo $$ 1<> " + started.path
			want := Exited
			if !ends {
				text += "; " + forever
				want = Cancelled
			}
			c := newCommand(t, text)
			c.Grace = time.Millisecond

			record, own := &recorder{}, make(chan int, 1)
			r := newRunner()
			r.group = grouper{kill: record.kill, limit: time.Millisecond, own: func() int { return <-own }}
			cancel, results := background(t, r, &c)

			line := started.next(t)
			id, err := strconv.Atoi(line)
			if err != nil {
				t.Fatal(err)
			}
			if !ends {
				killInTheEnd(t, line)
				cancel()
			}
			own <- id

			result := <-results
			if result.Outcome != want || result.Passed() || !errors.Is(result.Err, ErrStillRunning) || len(record.sent) != 0 {
				t.Errorf("result = %+v, sent %q, want %s, a refusal and nothing sent", result, record.sent, want)
			}
			if result.Err != nil && strings.Contains(result.Err.Error(), "when it was killed") {
				t.Errorf("error = %v, and nothing was killed", result.Err)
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
	id := 2
	if id == syscall.Getpgrp() {
		id = 3
	}
	if err := killGroup(record.kill, id); !errors.Is(err, syscall.ESRCH) || !slices.Equal(record.sent, []string{fmt.Sprintf("%d 9", -id)}) {
		t.Errorf("group %d: error = %v, sent %q, want one kill", id, err, record.sent)
	}
}
