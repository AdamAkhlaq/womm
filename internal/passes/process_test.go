package passes

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

const (
	// workerEnv is set for a process that does what a womm does. It starts no other. Its
	// input has a line each for the store, the journal, its name, its kind and the rounds.
	workerEnv = "WOMM_TEST_PASSES_WORKER"

	// everythingOld is after everything that is made while the test runs.
	everythingOld = 100 * 365 * day
)

func TestMain(m *testing.M) {
	if os.Getenv(workerEnv) != "" {
		job, err := io.ReadAll(os.Stdin)
		if err == nil {
			err = work(strings.Split(string(job), "\n"))
		}

		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		os.Exit(0)
	}

	os.Exit(m.Run())
}

// worker writes what it does into a file that all processes share. Each line is one write to
// the end of it, so the order of the lines is the order in which it was done.
type worker struct {
	store   *Store
	of      fingerprint.Fingerprint
	journal *os.File
	now     time.Time
	random  *rand.Rand
}

func work(job []string) error {
	rounds, err := strconv.Atoi(job[4])
	if err != nil {
		return err
	}

	journal, err := os.OpenFile(job[1], os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer func() { _ = journal.Close() }()

	of, err := fingerprint.Parse(strings.Repeat("f", 64))
	if err != nil {
		return err
	}

	seed := uint64(len(job[2]))
	for _, char := range []byte(job[2]) {
		seed = seed*31 + uint64(char)
	}

	w := &worker{New(job[0]), of, journal, now.Add(everythingOld), rand.New(rand.NewPCG(seed, 1))} //nolint:gosec // The same choices every time.

	// The kernel keeps what a killed process has written, so this shows nothing of syncs.
	w.store.sync = func(*os.File) error { return nil }

	for round := range rounds {
		// The parent kills some at such a line.
		fmt.Println(round)

		name := job[2] + "." + strconv.Itoa(round)

		switch job[3] {
		case "run":
			err = w.run(name)
		case "expiry":
			err = New(job[0]).RemoveExpired(context.Background(), w.now, day)
		default:
			_, err = New(job[0]).RemoveUnused(context.Background())
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func (w *worker) note(words ...string) error {
	_, err := w.journal.WriteString(strings.Join(words, " ") + "\n")

	return err
}

func (w *worker) run(name string) error {
	if w.random.IntN(3) == 0 {
		w.store.Close()
	}

	if w.random.IntN(3) > 0 {
		return w.look(name)
	}

	if err := w.note("ask", name); err != nil {
		return err
	}

	attempt, err := w.store.Begin(w.of)
	if err != nil {
		return err
	}

	if err := w.note("done", name); err != nil {
		return err
	}

	if w.random.IntN(4) > 0 {
		return w.save(attempt, name)
	}

	// For the others this is as if another attempt had begun.
	if err := w.note("ask", name+"-failed"); err != nil {
		return err
	}

	if err := attempt.Discard(); err != nil {
		return err
	}

	return w.note("done", name+"-failed")
}

func (w *worker) save(attempt *Attempt, name string) error {
	char := strings.Repeat("1", 64)

	part, err := fingerprint.Parse(char)
	if err != nil {
		return err
	}

	record := &Record{
		Name: "unit", Passed: true, Tree: char, Commit: char, Started: w.now, Womm: name,
		Check: fingerprint.Check{
			Fingerprint: w.of, Definition: part, Files: part, Setup: part, Versions: part, Machine: part, Environment: part, Copied: part,
		},
	}

	saved, err := attempt.Save(record)
	if err != nil {
		return err
	}

	return w.note("saved", name, strconv.FormatBool(saved))
}

func (w *worker) look(name string) error {
	if err := w.note("look", name); err != nil {
		return err
	}

	record, _, err := w.store.Find(w.of, w.now, day)
	if err != nil {
		return err
	}

	found := "nothing"
	if record != nil {
		found = record.Womm
	}

	return w.note("found", name, found)
}

// journal has the line at which each thing was done.
type journal struct {
	asked, done, looked map[string]int
	saved               map[string]int
	// lost are attempts that were not saved.
	lost map[string]int
	// found has what each look found, and at which line that was known.
	found map[string]sighting
}

type sighting struct {
	run string
	at  int
}

func readJournal(t *testing.T, path string) *journal {
	t.Helper()

	read := &journal{map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]sighting{}}

	for at, line := range strings.Split(strings.TrimSpace(string(readAll(t, path))), "\n") {
		words := strings.Fields(line)

		switch name := words[1]; {
		case words[0] == "ask":
			read.asked[name] = at
		case words[0] == "done":
			read.done[name] = at
		case words[0] == "look":
			read.looked[name] = at
		case words[0] == "found":
			read.found[name] = sighting{words[2], at}
		case words[2] == "true":
			read.saved[name] = at
		default:
			read.lost[name] = at
		}
	}

	return read
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // The test made it.
	must(t, err)

	return text
}

// between returns something that another one asked for before a line, and that was not done
// before an earlier line. A process that was killed may have done it or not.
func (j *journal) between(run string, from, to int) string {
	for other, asked := range j.asked {
		done, finished := j.done[other]
		if other != run && asked < to && (!finished || done > from) {
			return other
		}
	}

	return ""
}

// after returns something that was asked for after a line and done before a later one.
func (j *journal) after(from, to int) string {
	for other, asked := range j.asked {
		if done, finished := j.done[other]; finished && asked > from && done < to {
			return other
		}
	}

	return ""
}

func (j *journal) check(t *testing.T, nothingYoungGoes bool) {
	t.Helper()

	for name, seen := range j.found {
		if seen.run != "nothing" {
			if later := j.after(j.done[seen.run], j.looked[name]); later != "" {
				t.Errorf("%s found the pass of %s after %s", name, seen.run, later)
			}

			continue
		}

		for run, saved := range j.saved {
			if nothingYoungGoes && saved < j.looked[name] && j.between(run, j.asked[run], seen.at) == "" {
				t.Errorf("%s found nothing, and the pass of %s is young", name, run)
			}
		}
	}

	for run, at := range j.lost {
		if j.between(run, j.asked[run], at) == "" {
			t.Errorf("%s lost its right to save to nobody", run)
		}
	}
}

// Processes run, are killed and tidy up at any time. No pass is ever found that should not
// be, and no run loses its right to save, or its young pass, to one that tidies up.
func TestProcessesThatAreKilled(t *testing.T) {
	t.Parallel()

	for _, tidier := range []string{"expiry", "clean"} {
		t.Run(tidier, func(t *testing.T) {
			t.Parallel()

			top := t.TempDir()
			path := filepath.Join(top, "journal")
			must(t, os.WriteFile(path, nil, 0o600))

			var all sync.WaitGroup

			for i, kind := range []string{"run", "run", "run", tidier} {
				all.Go(func() {
					random := rand.New(rand.NewPCG(uint64(i), 7)) //nolint:gosec // The same choices every time.

					for life := range 12 {
						job := []string{filepath.Join(top, "passes"), path, fmt.Sprintf("%d.%d", i, life), kind, "60"}
						startAndKill(t, job, random.IntN(80))
					}
				})
			}

			all.Wait()

			read := readJournal(t, path)
			read.check(t, tidier == "expiry")

			passes := 0
			for _, seen := range read.found {
				if seen.run != "nothing" {
					passes++
				}
			}

			t.Logf("%d attempts, %d saved, %d not, and %d of %d looks found a pass", len(read.asked), len(read.saved), len(read.lost), passes, len(read.looked))

			if len(read.saved) == 0 || passes == 0 {
				t.Error("no pass was ever there, so this shows nothing")
			}

			// Whatever the killed ones left goes.
			store := New(filepath.Join(top, "passes"))
			if inUse, err := store.RemoveUnused(t.Context()); inUse != 0 || err != nil {
				t.Errorf("%d are in use (%v), want none", inUse, err)
			}

			if entries, err := os.ReadDir(store.folder); err != nil || len(entries) > 0 {
				t.Errorf("%v is left (%v), want nothing", entries, err)
			}
		})
	}
}

// startAndKill kills the process after some lines, unless it ends before that.
func startAndKill(t *testing.T, job []string, lines int) {
	t.Helper()

	own, err := os.Executable()
	if err != nil {
		t.Error(err)

		return
	}

	command := exec.CommandContext(t.Context(), own) //nolint:gosec // This test itself.
	command.Env = append(slices.Clone(os.Environ()), workerEnv+"=yes")
	command.Stdin = strings.NewReader(strings.Join(job, "\n"))

	var problem strings.Builder

	command.Stderr = &problem

	output, err := command.StdoutPipe()
	if err == nil {
		err = command.Start()
	}

	if err != nil {
		t.Error(err)

		return
	}

	killed := false

	for scanner := bufio.NewScanner(output); scanner.Scan(); lines-- {
		if lines == 0 {
			killed = command.Process.Kill() == nil
		}
	}

	if err := command.Wait(); err != nil && !killed {
		t.Errorf("%v: %s", err, problem.String())
	}
}
