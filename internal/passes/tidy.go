package passes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// tries bounds the waiting for somebody who is tidying up a folder, to about a second.
const tries = 1000

// longestRemoval is how long a run may take to remove what has expired. Its user waits
// meanwhile, and so does the next run in the same working folder.
const longestRemoval = time.Second

var markPattern = regexp.MustCompile(`^run-[A-Z2-7]{26}$`)

// errEnough ends each without a failure.
var errEnough = errors.New("the rest can wait")

// use takes the lock that says that a run uses the folder. Several can have it at once.
// Whoever tidies up needs it alone, for a moment. If that takes too long, because that
// womm was stopped in the middle, the run goes on without the lock: it can then lose a pass,
// but never get one that it should not have.
func (s *Store) use(folder *os.Root) (*os.File, error) {
	lock, err := folder.Open(".")
	if err != nil {
		return nil, err
	}

	for range tries {
		err = flock(lock, syscall.LOCK_SH)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}

		s.pause()
	}

	if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
		_ = lock.Close()

		return nil, err
	}

	return lock, nil
}

// flock never waits. The kernel takes the lock away when the process ends, however it ends.
func flock(file *os.File, how int) error {
	for {
		err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// release ends the lock itself, because closing is not enough: a process that is being
// started has a copy of the file for a moment.
func release(lock *os.File) {
	_ = flock(lock, syscall.LOCK_UN)
	_ = lock.Close()
}

// RemoveExpired removes the results that are at least limit old, and what killed runs left.
// Give it the longest max_age of the config, at the end of a run. It never removes a pass
// that is younger, or one that a run in progress uses. After about a second it leaves the
// rest to the next run, and that is no error.
//
// An error is only worth a warning. The passes that are left are not used when they are too
// old, and the next run tries again.
func (s *Store) RemoveExpired(ctx context.Context, now time.Time, limit time.Duration) error {
	var began time.Time

	// The clock starts at the first folder, so that a disk that is slow to list them does not
	// use up the time in every run.
	enough := func() bool {
		if began.IsZero() {
			began = s.clock()

			return false
		}

		return s.clock().Sub(began) >= longestRemoval
	}

	_, err := s.tidy(ctx, enough, func(seen fs.FileInfo) bool { return now.Sub(seen.ModTime()) >= limit }, func(record *Record) bool {
		return now.Sub(record.Started) >= limit
	})

	return err
}

// RemoveUnused removes every result that no run in progress uses, whatever its age. It
// returns how many were left because a run uses them.
func (s *Store) RemoveUnused(ctx context.Context) (inUse int, err error) {
	return s.tidy(ctx, func() bool { return false }, func(fs.FileInfo) bool { return true }, func(*Record) bool { return true })
}

// Usage returns how much of the disk the store takes, and how many results it has. After an
// error, or when ctx ends, it returns what it has counted.
func (s *Store) Usage(ctx context.Context) (bytes int64, results int, err error) {
	err = s.each(ctx, "looked at", func(seen fs.FileInfo) error {
		bytes += sizeOf(seen)

		return s.inside(seen.Name(), func(folder *os.Root, _ *os.File, names []string) error {
			for _, name := range names {
				// It may be gone by now.
				if info, lookErr := folder.Lstat(name); lookErr == nil {
					bytes += sizeOf(info)

					if name == passName {
						results++
					}
				}
			}

			return nil
		})
	})

	return bytes, results, err
}

// sizeOf returns what a file takes on the disk, which is more than its length.
func sizeOf(info fs.FileInfo) int64 {
	if status, ok := info.Sys().(*syscall.Stat_t); ok {
		return status.Blocks * 512
	}

	return info.Size()
}

// tidy goes through the folders that are old, until it was enough, and removes each result
// that is expired or cannot be used, all marks, and the folder if nothing is left.
// Everything that womm did not make stays.
//
// It needs no sync: a pass that comes back after a power loss is as true as it was, until an
// attempt begins or ends, and that syncs.
func (s *Store) tidy(ctx context.Context, enough func() bool, old func(folder fs.FileInfo) bool, expired func(*Record) bool) (inUse int, err error) {
	err = s.each(ctx, "tidied up", func(seen fs.FileInfo) error {
		if enough() {
			return errEnough
		}

		// Whatever is made, renamed or removed in a folder makes it young again, so one look
		// is enough for most of them.
		if !old(seen) {
			return nil
		}

		return s.inside(seen.Name(), func(folder *os.Root, itself *os.File, names []string) error {
			s.reached("folder listed")

			switch lockErr := flock(itself, syscall.LOCK_EX); {
			case errors.Is(lockErr, syscall.EWOULDBLOCK):
				inUse++

				return nil
			case lockErr != nil:
				return lockErr
			}

			s.reached("folder locked alone")

			return s.tidyFolder(folder, seen.Name(), names, expired)
		})
	})

	return inUse, err
}

// tidyFolder needs the lock, which says that no attempt is going on. So every mark is one
// that a killed run left.
func (s *Store) tidyFolder(folder *os.Root, name string, names []string, expired func(*Record) bool) error {
	doomed := slices.DeleteFunc(names, func(name string) bool { return !markPattern.MatchString(name) })
	if s.isExpired(folder, name, expired) {
		doomed = append(doomed, passName)
	}

	s.reached("folder looked through")

	for _, name := range doomed {
		if info, err := folder.Lstat(name); err != nil || !info.Mode().IsRegular() {
			continue
		}

		if err := remove(folder, name); err != nil {
			return err
		}
	}

	s.reached("folder emptied")

	// Unlike os.Remove, this removes nothing but an empty folder, whatever is there by now.
	err := syscall.Rmdir(filepath.Join(s.folder, name))
	if errors.Is(err, fs.ErrExist) {
		// It is not empty.
		return nil
	}

	return err
}

// isExpired is also true for a record that cannot be used, by this womm at least.
func (s *Store) isExpired(folder *os.Root, name string, expired func(*Record) bool) bool {
	of, err := fingerprint.Parse(name)
	if err != nil {
		return false
	}

	text, err := s.read(folder)
	if err != nil {
		return true
	}

	record, err := decode(text, of)

	return err != nil || expired(record)
}

// each calls do for every folder of a fingerprint, and goes on after an error, but not after
// errEnough.
func (s *Store) each(ctx context.Context, done string, do func(seen fs.FileInfo) error) error {
	var (
		first  error
		failed int
	)

	names, err := s.list()
	if err != nil {
		return cannot("read", s.folder, err)
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return fmt.Errorf("womm was stopped before it had %s all its passes in %q: %w. The next time does the rest", done, s.folder, context.Cause(ctx))
		}

		if _, err := fingerprint.Parse(name); err != nil {
			continue
		}

		seen, err := os.Lstat(filepath.Join(s.folder, name))
		if err == nil && seen.IsDir() {
			err = do(seen)
		}

		if errors.Is(err, errEnough) {
			break
		}

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed++

			if first == nil {
				first = err
			}
		}
	}

	if failed > 0 {
		return fmt.Errorf("%d of the folders were not %s: %w", failed, done, cannot("use", s.folder, first))
	}

	return nil
}

func (s *Store) list() ([]string, error) {
	folder, err := os.Open(s.folder + "/.")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()

	return folder.Readdirnames(-1)
}

// inside opens the folder of a fingerprint, which has to be a real one, and lists it.
func (s *Store) inside(name string, do func(folder *os.Root, itself *os.File, names []string) error) error {
	folder, err := s.openFolder(filepath.Join(s.folder, name))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()

	itself, err := folder.Open(".")
	if err != nil {
		return err
	}
	defer release(itself)

	names, err := itself.Readdirnames(-1)
	if err != nil {
		return err
	}

	return do(folder, itself, names)
}
