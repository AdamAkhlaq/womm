package ports

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/lock"
)

// alwaysFree stands in for the test of a real port, so that no other program can
// decide the outcome.
func alwaysFree(int) (bool, error) { return true, nil }

func release(t *testing.T, reservation *Reservation) {
	t.Helper()

	if err := reservation.Release(); err != nil {
		t.Error(err)
	}
}

func reserveFake(t *testing.T, folder string, names []string, untried ...int) *Reservation {
	t.Helper()

	reservation, err := reserve(folder, names, untried, alwaysFree)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { release(t, reservation) })

	return reservation
}

// isReserved says whether someone holds the lock of a port.
func isReserved(t *testing.T, folder string, port int) bool {
	t.Helper()

	held, err := lock.Acquire(filepath.Join(folder, strconv.Itoa(port)))
	if _, reserved := errors.AsType[*lock.HeldError](err); reserved {
		return true
	}

	if err != nil {
		t.Fatal(err)
	}

	if err := held.Release(); err != nil {
		t.Fatal(err)
	}

	return false
}

func assertReserved(t *testing.T, folder string, want bool, ports ...int) {
	t.Helper()

	for _, port := range ports {
		if got := isReserved(t, folder, port); got != want {
			t.Errorf("port %d is reserved: %v, want %v", port, got, want)
		}
	}
}

func TestEachNameGetsItsOwnReservedPort(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	names := manyNames(50)

	reservation, err := Reserve(folder, names)
	if err != nil {
		t.Fatal(err)
	}

	defer release(t, reservation)

	ports := reservation.Ports()
	if len(ports) != len(names) {
		t.Errorf("got %d ports, want %d", len(ports), len(names))
	}

	seen := map[int]bool{}

	for _, name := range names {
		port := ports[name]
		if seen[port] || port < firstPort || port > lastPort {
			t.Errorf("%s has port %d, which another name has or is not from %d to %d", name, port, firstPort, lastPort)
		}

		seen[port] = true

		assertReserved(t, folder, true, port)
	}
}

func TestReservedPortIsNotHandedOut(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	reserveFake(t, folder, []string{"app"}, 1)

	second := reserveFake(t, folder, []string{"app"}, 1, 2)
	if got := second.Ports()["app"]; got != 2 {
		t.Errorf("got port %d, want 2", got)
	}

	if _, err := reserve(folder, []string{"app"}, []int{1, 2}, alwaysFree); !errors.Is(err, ErrNoFreePort) {
		t.Errorf("got the error %v, want %v", err, ErrNoFreePort)
	}
}

func TestPortIsLockedBeforeItIsTested(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	reserveFake(t, folder, []string{"other"}, 1)

	var tested []int

	reservation, err := reserve(folder, []string{"app"}, []int{1, 2, 3}, func(port int) (bool, error) {
		tested = append(tested, port)
		assertReserved(t, folder, true, port)

		return port == 3, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	defer release(t, reservation)

	if want := []int{2, 3}; !slices.Equal(tested, want) {
		t.Errorf("tested the ports %v, want %v", tested, want)
	}

	assertReserved(t, folder, false, 2)
}

func TestReservationIsAllOrNothing(t *testing.T) {
	t.Parallel()

	names := []string{"app", "db", "mail"}
	broken := errors.New("broken")

	for name, test := range map[string]struct {
		prepare func(t *testing.T, folder string)
		third   func() (bool, error)
		cause   error
	}{
		"the third is in use":             {third: func() (bool, error) { return false, nil }, cause: ErrNoFreePort},
		"the third cannot be tested":      {third: func() (bool, error) { return false, broken }, cause: broken},
		"the third has no usable file":    {prepare: makeFolder, cause: syscall.EISDIR},
		"the third is reserved elsewhere": {prepare: func(t *testing.T, folder string) { t.Helper(); reserveFake(t, folder, []string{"x"}, 3) }, cause: ErrNoFreePort},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			folder := t.TempDir()
			if test.prepare != nil {
				test.prepare(t, folder)
			}

			reservation, err := reserve(folder, names, []int{1, 2, 3}, func(port int) (bool, error) {
				if port == 3 {
					return test.third()
				}

				return true, nil
			})
			if reservation != nil || !errors.Is(err, test.cause) {
				t.Fatalf("got %v and the error %v, want only %v", reservation, err, test.cause)
			}

			if !strings.Contains(err.Error(), `could not reserve a port for "mail"`) {
				t.Errorf("the error %q does not name the port", err)
			}

			assertReserved(t, folder, false, 1, 2)
		})
	}
}

// makeFolder puts a folder where the lock file of port 3 belongs.
func makeFolder(t *testing.T, folder string) {
	t.Helper()

	if err := os.Mkdir(filepath.Join(folder, "3"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestPortThatCouldNotBeTestedIsNotKept(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()

	_, err := reserve(folder, []string{"app"}, []int{1, 2}, func(int) (bool, error) { return true, errors.New("broken") })
	if err == nil {
		t.Error("got no error")
	}

	assertReserved(t, folder, false, 1, 2)
}

func TestSecondReleaseDoesNotEndALaterReservation(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	names := []string{"app", "db"}

	first := reserveFake(t, folder, names, 1, 2)
	assertReserved(t, folder, true, 1, 2)
	release(t, first)
	assertReserved(t, folder, false, 1, 2)

	reserveFake(t, folder, names, 1, 2)
	release(t, first)
	assertReserved(t, folder, true, 1, 2)
}

func TestReleaseReportsFailureAndGoesOn(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	reservation := reserveFake(t, folder, []string{"app"}, 1)

	// Releasing a lock that was never acquired fails.
	partly := &Reservation{locks: append([]*lock.Lock{{}}, reservation.locks...)}

	for range 2 {
		if err := partly.Release(); err == nil || !strings.Contains(err.Error(), "no lock to release") {
			t.Errorf("got the error %v, want the failure of the first lock", err)
		}

		assertReserved(t, folder, false, 1)
	}
}

func TestNoNamesReserveNothing(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")

	reservation, err := Reserve(missing, nil)
	if err != nil {
		t.Fatal(err)
	}

	if ports := reservation.Ports(); len(ports) != 0 {
		t.Errorf("got the ports %v, want none", ports)
	}

	release(t, reservation)

	if _, err := os.Lstat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder was made, or could not be looked for: %v", err)
	}
}

func TestRepeatedNameIsRefused(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()

	_, err := Reserve(folder, []string{"app", "db", "app"})
	if err == nil || !strings.Contains(err.Error(), `"app" is listed twice`) {
		t.Errorf("got the error %v, want one that names the repeated port", err)
	}

	assertEntries(t, folder, 0)
}

func TestPortsReturnsACopy(t *testing.T) {
	t.Parallel()

	reservation := reserveFake(t, t.TempDir(), []string{"app"}, 1)
	reservation.Ports()["app"] = 9

	if got := reservation.Ports()["app"]; got != 1 {
		t.Errorf("got port %d, want 1", got)
	}
}

func TestEveryPortIsTriedOnceAndThenItFails(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	tries := map[int]int{}

	_, err := reserve(folder, []string{"app", "db"}, candidates(), func(port int) (bool, error) {
		tries[port]++

		// The first name gets the tenth port. The second must go on from there.
		return len(tries) == 10, nil
	})
	if !errors.Is(err, ErrNoFreePort) || !strings.Contains(err.Error(), "from 23000 to 23999") || !strings.Contains(err.Error(), "try again") {
		t.Errorf("got the error %v, want %v", err, ErrNoFreePort)
	}

	for port := firstPort; port <= lastPort; port++ {
		if tries[port] != 1 {
			t.Errorf("port %d was tried %d times, want once", port, tries[port])
		}
	}

	if len(tries) != 1000 {
		t.Errorf("tried %d ports, want 1000", len(tries))
	}

	// This is all that womm can ever leave behind.
	assertEntries(t, folder, 1000)
}

func assertEntries(t *testing.T, folder string, want int) {
	t.Helper()

	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != want {
		t.Errorf("the folder has %d entries, want %d", len(entries), want)
	}
}

func TestOrderIsRandom(t *testing.T) {
	t.Parallel()

	if slices.Equal(candidates(), candidates()) {
		t.Error("two runs would try the ports in the same order")
	}
}

func TestUnusableFolderIsAnError(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		folder func(t *testing.T) string
		advice string
	}{
		"missing": {
			folder: func(t *testing.T) string { t.Helper(); return filepath.Join(t.TempDir(), "missing") },
			advice: "Create that folder",
		},
		"file": {
			folder: func(t *testing.T) string {
				t.Helper()

				path := filepath.Join(t.TempDir(), "file")
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}

				return path
			},
			advice: "Create that folder",
		},
		"unwritable": {
			folder: func(t *testing.T) string {
				t.Helper()

				if os.Geteuid() == 0 {
					t.Skip("root may write to every folder")
				}

				path := filepath.Join(t.TempDir(), "unwritable")
				if err := os.Mkdir(path, 0o500); err != nil {
					t.Fatal(err)
				}

				return path
			},
			advice: "may write to both",
		},
		"relative": {
			folder: func(t *testing.T) string { t.Helper(); return "ports" },
			advice: "Give its full path",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := Reserve(test.folder(t), []string{"app"})
			if err == nil || errors.Is(err, ErrNoFreePort) || !strings.Contains(err.Error(), test.advice) {
				t.Errorf("got the error %v, want one that says %q", err, test.advice)
			}
		})
	}
}

func TestRunsAtTheSameTimeGetDifferentPorts(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	seen := map[int]bool{}

	// Together they take 400 of the 1000 ports, so without locks they would clash.
	for i, run := range startHelpers(t, folder, 4) {
		if len(run.ports) != portsPerHelper {
			t.Errorf("run %d got %d ports, want %d", i, len(run.ports), portsPerHelper)
		}

		for _, port := range run.ports {
			if seen[port] {
				t.Errorf("port %d was handed out twice", port)
			}

			seen[port] = true
		}

		assertReserved(t, folder, true, run.ports...)
	}
}

func TestPortsOfAKilledRunAreFree(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	names := manyNames(portsPerHelper)
	run := startHelpers(t, folder, 1)[0]

	if _, err := reserve(folder, names[:1], run.ports, alwaysFree); !errors.Is(err, ErrNoFreePort) {
		t.Fatalf("got the error %v while the run holds its ports, want %v", err, ErrNoFreePort)
	}

	// The run starts no process, so nothing else can have a copy of its locks and
	// they are gone once it has been waited for.
	run.kill()
	reserveFake(t, folder, names, run.ports...)
}
