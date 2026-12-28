package runlog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/runenv"
)

func start(t *testing.T, folder string) Run {
	t.Helper()

	id, err := runenv.NewRunID()
	if err != nil {
		t.Fatal(err)
	}

	return startAs(t, folder, id)
}

func startAs(t *testing.T, folder, id string) Run {
	t.Helper()

	run, err := Start(folder, id)
	if err != nil {
		t.Fatal(err)
	}

	if run.ID != id {
		t.Errorf("the run's id is %q, want %q", run.ID, id)
	}

	return run
}

func assertRuns(t *testing.T, folder string, want ...Run) {
	t.Helper()

	got, err := Runs(folder)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(got, want) {
		t.Errorf("the runs are %v, want %v", got, want)
	}
}

func assertAdvice(t *testing.T, err error, advice string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), advice) {
		t.Errorf("got %v, want an error that says %q", err, advice)
	}
}

func logPath(t *testing.T, run Run, command Command) string {
	t.Helper()

	path, err := run.LogPath(command)
	if err != nil {
		t.Fatal(err)
	}

	return path
}

func mkdir(t *testing.T, path string) {
	t.Helper()

	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path string) {
	t.Helper()

	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func assertExists(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Lstat(path); err != nil {
		t.Error(err)
	}
}

// strays puts things in a logs folder that are not runs, and returns their
// paths and that of a file in a folder that one of them leads to.
func strays(t *testing.T, folder string) []string {
	t.Helper()

	outside := t.TempDir()
	kept := filepath.Join(outside, "kept")
	write(t, kept)

	paths := []string{kept}

	for _, name := range []string{
		"notes",
		"raaaaaaaaaaaa",
		"000000000900",
		"000000000900-setup",
		"000000000900-raaaaaaaaaaa1",
		"000000000900-raaaaaaaaaaaa.old",
		"00000000900-raaaaaaaaaaaa",
		"0000000000900-raaaaaaaaaaaa",
		"1000000000000000000-raaaaaaaaaaaa",
		"-00000000900-raaaaaaaaaaaa",
		"000000000900-saaaaaaaaaaaa",
	} {
		path := filepath.Join(folder, name)
		mkdir(t, path)
		write(t, filepath.Join(path, "setup.log"))
		paths = append(paths, path)
	}

	file := filepath.Join(folder, "000000000901-raaaaaaaaaaaa")
	write(t, file)

	link := filepath.Join(folder, "000000000902-raaaaaaaaaaaa")
	symlink(t, outside, link)

	broken := filepath.Join(folder, "000000000903-raaaaaaaaaaaa")
	symlink(t, filepath.Join(outside, "missing"), broken)

	return append(paths, file, link, broken)
}

func TestNoRun(t *testing.T) {
	t.Parallel()

	withStrays := t.TempDir()
	strays(t, withStrays)

	for name, folder := range map[string]string{
		"empty":       t.TempDir(),
		"missing":     filepath.Join(t.TempDir(), "missing"),
		"only strays": withStrays,
	} {
		runs, err := Runs(folder)

		var none *NoRunError
		if len(runs) != 0 || !errors.As(err, &none) || none.Folder != folder {
			t.Errorf("%s: got %v, %v, want a NoRunError", name, runs, err)
		}

		assertAdvice(t, err, "Run womm here first")
	}
}

func TestRunsNewestFirst(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	strays(t, folder)

	// The ids are in neither order.
	first := startAs(t, folder, "rmmmmmmmmmmmm")
	assertRuns(t, folder, first)

	second := startAs(t, folder, "raaaaaaaaaaaa")
	assertRuns(t, folder, second, first)

	want := []Run{second, first}
	for range 10 {
		want = slices.Insert(want, 0, start(t, folder))
		assertRuns(t, folder, want...)
	}
}

func TestOrderDoesNotRestOnTime(t *testing.T) {
	t.Parallel()

	for name, step := range map[string]time.Duration{
		"one instant":      0,
		"a clock set back": -time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			when := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

			var want []Run

			for range 5 {
				run := start(t, folder)
				if err := os.Chtimes(run.path, when, when); err != nil {
					t.Fatal(err)
				}

				when = when.Add(step)
				want = slices.Insert(want, 0, run)
			}

			assertRuns(t, folder, want...)
		})
	}
}

func TestRunWithoutLogsIsStillTheLast(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	first := start(t, folder)
	write(t, logPath(t, first, Check("unit")))

	// As a run leaves it that is killed before its first command.
	killed := start(t, folder)

	assertRuns(t, folder, killed, first)
}

func TestTwoRunsWithOneNumber(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	lower := startAs(t, folder, "raaaaaaaaaaaa")

	// As a second run leaves it that looked before the first had its folder.
	higher := Run{ID: "rbbbbbbbbbbbb", number: lower.number, path: filepath.Join(folder, "000000000001-rbbbbbbbbbbbb")}
	mkdir(t, higher.path)
	assertRuns(t, folder, higher, lower)

	// Neither removes the other.
	for _, run := range []Run{lower, higher} {
		if err := run.Prune(0); err != nil {
			t.Error(err)
		}
	}

	assertRuns(t, folder, higher, lower)

	next := start(t, folder)
	assertRuns(t, folder, next, higher, lower)
}

func TestStartsAtOnce(t *testing.T) {
	t.Parallel()

	const count = 30

	folder := t.TempDir()
	started := make([]Run, count)
	failures := make([]error, count)
	ready := make(chan struct{})

	var group sync.WaitGroup

	for i := range count {
		id, err := runenv.NewRunID()
		if err != nil {
			t.Fatal(err)
		}

		group.Go(func() {
			<-ready

			started[i], failures[i] = Start(folder, id)
		})
	}

	close(ready)
	group.Wait()

	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}

	runs, err := Runs(folder)
	if err != nil {
		t.Fatal(err)
	}

	if len(runs) != count {
		t.Errorf("%d folders for %d runs", len(runs), count)
	}

	for _, run := range started {
		if !slices.Contains(runs, run) {
			t.Errorf("%v is not among the runs", run)
		}
	}

	if next := start(t, folder); next.number <= runs[0].number {
		t.Errorf("the next run has number %d, after %d", next.number, runs[0].number)
	}
}

func TestHighNumbers(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	first := start(t, folder)

	// Someone else's folder that looks like a run's, with every digit a nine.
	forged := filepath.Join(folder, "999999999999-raaaaaaaaaaaa")
	mkdir(t, forged)

	next := start(t, folder)
	if want := "1000000000000-" + next.ID; filepath.Base(next.path) != want {
		t.Errorf("the next run is in %q, want %q", next.path, want)
	}

	last := start(t, folder)
	assertRuns(t, folder, last, next, Run{ID: "raaaaaaaaaaaa", number: 999_999_999_999, path: forged}, first)

	// It counts as an old run, so it goes when its turn comes.
	if err := last.Prune(2); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, last, next)

	highest := filepath.Join(folder, "999999999999999999-raaaaaaaaaaaa")
	mkdir(t, highest)

	_, err := Start(folder, "rbbbbbbbbbbbb")
	assertAdvice(t, err, "Move it away")
	assertAdvice(t, err, highest)

	if err := os.Remove(highest); err != nil {
		t.Fatal(err)
	}

	start(t, folder)
}

func TestStartRefuses(t *testing.T) {
	t.Parallel()

	const id = "raaaaaaaaaaaa"

	folder := t.TempDir()

	file := filepath.Join(t.TempDir(), "file")
	write(t, file)

	missing := filepath.Join(t.TempDir(), "missing")

	for name, test := range map[string]struct{ folder, id, advice string }{
		"no folder":            {"", id, "report it"},
		"relative folder":      {"logs", id, "report it"},
		"folder with dots":     {folder + "/x/..", id, "report it"},
		"folder with a slash":  {folder + "/", id, "report it"},
		"missing folder":       {missing, id, "Make sure that"},
		"file":                 {file, id, "Make sure that"},
		"empty id":             {folder, "", "report it"},
		"id with a separator":  {folder, "r/../aaaaaaaa", "report it"},
		"id with capitals":     {folder, "rAAAAAAAAAAAA", "report it"},
		"id with a line break": {folder, id + "\n", "report it"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run, err := Start(test.folder, test.id)
			if run != (Run{}) {
				t.Errorf("got the run %v", run)
			}

			assertAdvice(t, err, test.advice)
		})
	}

	_, err := Start(missing, id)
	assertAdvice(t, err, fmt.Sprintf("Make sure that %q is a folder", missing))

	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%v does not wrap its cause", err)
	}

	t.Cleanup(func() {
		if _, err := os.Lstat(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the missing folder was made (stat gave %v)", err)
		}

		if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
			t.Errorf("a refused run left %v, %v", entries, err)
		}
	})
}

func TestRunsCannotRead(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	write(t, file)

	_, err := Runs(file)
	assertAdvice(t, err, "Make sure that")
	assertAdvice(t, err, fmt.Sprintf("the logs in %q", file))

	if !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("%v does not wrap its cause", err)
	}

	for _, folder := range []string{"", ".", "logs", t.TempDir() + "/", t.TempDir() + "/x/../logs"} {
		runs, err := Runs(folder)
		if runs != nil {
			t.Errorf("%q has the runs %v", folder, runs)
		}

		assertAdvice(t, err, "report it")
	}

	assertAdvice(t, Run{number: 1, path: filepath.Join(file, "run")}.Prune(1), "Make sure that")
}

// The umask belongs to the whole process, so this test runs alone.
func TestModes(t *testing.T) { //nolint:paralleltest // See above.
	for _, umask := range []int{0, 0o077} {
		folder := t.TempDir()

		old := syscall.Umask(umask)
		run, err := Start(folder, "raaaaaaaaaaaa")
		syscall.Umask(old)

		if err != nil {
			t.Fatal(err)
		}

		info, err := os.Lstat(run.path)
		if err != nil {
			t.Fatal(err)
		}

		if got, want := info.Mode()&(fs.ModeType|fs.ModePerm), fs.ModeDir|0o700; got != want {
			t.Errorf("under umask %03o the mode is %v, want %v", umask, got, want)
		}
	}
}

func TestLogPath(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	run := startAs(t, folder, "raaaaaaaaaaaa")
	seen := map[string]bool{}
	longest := strings.Repeat("a", 200)

	for want, command := range map[string]Command{
		"setup.log":                 Setup(),
		"versions-1.log":            Versions(1),
		"versions-12.log":           Versions(12),
		"before-1.log":              Before(1),
		"after-1.log":               After(1),
		"check-unit.log":            Check("unit"),
		"check-1.log":               Check("1"),
		"check-setup.log":           Check("setup"),
		"check-before-1.log":        Check("before-1"),
		"check-after-1.log":         Check("after-1"),
		"check-versions-1.log":      Check("versions-1"),
		"check-check-unit.log":      Check("check-unit"),
		"check-" + longest + ".log": Check(longest),
	} {
		path := logPath(t, run, command)
		if path != filepath.Join(folder, "000000000001-raaaaaaaaaaaa", want) {
			t.Errorf("the log of %s is %q, want the name %q", command, path, want)
		}

		// On a file system that ignores case, two names could still be one file.
		if name := strings.ToLower(path); seen[name] {
			t.Errorf("%q is the log of two commands", path)
		} else {
			seen[name] = true
		}

		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q was made (stat gave %v)", path, err)
		}

		write(t, path)
	}
}

func TestLogPathRefuses(t *testing.T) {
	t.Parallel()

	run := start(t, t.TempDir())

	for _, command := range []Command{
		{},
		Versions(0),
		Before(-1),
		After(0),
		Check(""),
		Check("."),
		Check(".."),
		Check("../unit"),
		Check("a/b"),
		Check(`a\b`),
		Check("Unit"),
		Check("a.b"),
		Check("a_b"),
		Check("a b"),
		Check("unit\n"),
		Check("a\x00b"),
		Check("é"),
		Check(strings.Repeat("a", 201)),
	} {
		path, err := run.LogPath(command)
		if path != "" {
			t.Errorf("the log of %s is %q", command, path)
		}

		assertAdvice(t, err, "report it")
		assertAdvice(t, err, command.String())
	}
}

func TestCommandsInMessages(t *testing.T) {
	t.Parallel()

	for want, command := range map[string]Command{
		"setup":              Setup(),
		"versions command 1": Versions(1),
		"before command 2":   Before(2),
		"after command 3":    After(3),
		`check "unit"`:       Check("unit"),
		`check "\x1b[2J"`:    Check("\x1b[2J"),
	} {
		if got := command.String(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ runs, keep, want int }{
		"fewer than the limit":   {3, 5, 3},
		"the limit":              {5, 5, 5},
		"one more":               {6, 5, 5},
		"many more":              {30, 20, 20},
		"only this one":          {3, 1, 1},
		"never this one":         {3, 0, 1},
		"never, even below zero": {3, -1, 1},
		"alone":                  {1, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			left := strays(t, folder)

			var runs []Run

			for range test.runs {
				run := start(t, folder)
				write(t, logPath(t, run, Setup()))
				runs = slices.Insert(runs, 0, run)
			}

			if err := runs[0].Prune(test.keep); err != nil {
				t.Error(err)
			}

			assertRuns(t, folder, runs[:test.want]...)

			for _, run := range runs[:test.want] {
				assertExists(t, logPath(t, run, Setup()))
			}

			for _, path := range left {
				assertExists(t, path)
			}
		})
	}
}

func TestPruneLeavesNewerRuns(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	oldest, older, current := start(t, folder), start(t, folder), start(t, folder)

	// As from a caller that has the wrong run.
	if err := older.Prune(0); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, current, older)

	if _, err := os.Lstat(oldest.path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%q is still there (stat gave %v)", oldest.path, err)
	}

	forged := Run{ID: "raaaaaaaaaaaa", number: 900, path: filepath.Join(folder, "000000000900-raaaaaaaaaaaa")}
	mkdir(t, forged.path)

	if err := current.Prune(1); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, forged, current)
}

func TestPruneDoesNotFollowLinks(t *testing.T) {
	t.Parallel()

	folder, outside := t.TempDir(), t.TempDir()
	kept := filepath.Join(outside, "kept")
	write(t, kept)

	old := start(t, folder)
	symlink(t, outside, filepath.Join(old.path, "folder"))
	symlink(t, kept, logPath(t, old, Setup()))

	run := start(t, folder)
	if err := run.Prune(1); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, run)
	assertExists(t, kept)
}

func TestPruneWhileALogIsWritten(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	old := start(t, folder)

	log, err := os.Create(logPath(t, old, Check("unit")))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close() //nolint:errcheck // Nothing reads what was written.

	run := start(t, folder)
	if err := run.Prune(1); err != nil {
		t.Error(err)
	}

	if _, err := log.WriteString("still going\n"); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, run)
}

// The failure is made up, because nothing in a folder stops root from removing
// it.
func TestPruneCarriesOnAfterAFailure(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	first, second, third, fourth := start(t, folder), start(t, folder), start(t, folder), start(t, folder)
	last := start(t, folder)
	broken := map[string]error{second.path: errors.New("broken"), fourth.path: errors.New("stuck")}

	err := last.prune(1, func(path string) error {
		if failure := broken[path]; failure != nil {
			return failure
		}

		return os.RemoveAll(path)
	})

	for path, failure := range broken {
		if !errors.Is(err, failure) {
			t.Errorf("got %v, want it to include %v", err, failure)
		}

		assertAdvice(t, err, path)
	}

	assertAdvice(t, err, "by hand")
	assertRuns(t, folder, last, fourth, second)

	for _, run := range []Run{first, third} {
		if _, err := os.Lstat(run.path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q is still there (stat gave %v)", run.path, err)
		}
	}

	// The next run tries again.
	if err := last.Prune(1); err != nil {
		t.Error(err)
	}

	assertRuns(t, folder, last)
}

func TestPruneCannotRemove(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can remove a file from a folder that nobody may write to")
	}

	folder := t.TempDir()
	// Runs are removed from the newest on, so the oldest comes after the failure.
	start(t, folder)

	second := start(t, folder)
	write(t, logPath(t, second, Setup()))

	if err := os.Chmod(second.path, 0o500); err != nil { //nolint:gosec // The folder must be readable but not writable.
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(second.path, 0o700); err != nil { //nolint:gosec // A folder needs the bit that lets it be searched.
			t.Error(err)
		}
	})

	last := start(t, folder)

	err := last.Prune(1)
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("got %v, want a refusal", err)
	}

	assertAdvice(t, err, second.path)
	assertRuns(t, folder, last, second)
}
