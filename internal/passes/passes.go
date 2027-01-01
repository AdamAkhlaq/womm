// Package passes keeps the results of checks, so that womm can skip a check that has
// passed on exactly the same inputs.
//
// It decides what may count as passed, so every doubt means that the check runs. What
// that settles, and what the caller owes, is in docs/decisions/2026-12-30-pass-store.md.
package passes

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

const (
	folderMode = 0o700
	fileMode   = 0o600

	// passName is the only file that Find reads. Each fingerprint has a folder of its own
	// for it.
	passName = "pass"

	// noMark is the mark of an attempt that has ended. No file ever has this name.
	noMark = "ended"

	// maxRecord bounds the memory that a damaged file takes. An output of full length takes
	// 360 KB at most, if JSON has six characters for each of its own.
	maxRecord = 1 << 20

	fault = "This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues"
)

var errChanged = errors.New("another program changed it at that moment")

// Store is the folder that holds the passes of one project. Every womm of this user may
// use it at the same time. No lock is needed for a pass to be true. The locks in it only
// keep what a run uses from being tidied away.
type Store struct {
	folder string

	mutex sync.Mutex
	// held has the lock of each folder whose pass this run has found or saved.
	held map[string]*os.File

	// The rest is replaced in tests.

	// sync returns when what was written to a file or folder is on the disk.
	sync func(*os.File) error
	// reached is called at each point where a test does what another womm could do.
	reached func(point string)
	// pause is called between two tries to lock a folder.
	pause func()
	// clock tells how long something has taken.
	clock func() time.Time
}

// New takes the folder that storage.PassesDir returned.
func New(folder string) *Store {
	return &Store{
		folder: folder, held: map[string]*os.File{}, sync: (*os.File).Sync, reached: func(string) {},
		pause: func() { <-time.After(time.Millisecond) }, clock: time.Now,
	}
}

// Close lets go of the passes that Find returned and Save saved, once the run does not
// need them any more. Until then RemoveExpired and RemoveUnused leave them alone.
func (s *Store) Close() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	for path, lock := range s.held {
		release(lock)
		delete(s.held, path)
	}
}

// hold keeps a lock until Close. One lock for each folder is enough.
func (s *Store) hold(path string, lock *os.File) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if _, found := s.held[path]; found {
		release(lock)

		return
	}

	s.held[path] = lock
}

// Find returns the record of a check with this fingerprint that passed, less than maxAge
// before now. The check may have had another name then. Otherwise the record is nil and the
// check has to run. Then why says the reason, for the user, and there is no error: a record
// that cannot be used is no failure.
//
// An error means that the store itself cannot be read, or a fault in womm.
func (s *Store) Find(of fingerprint.Fingerprint, now time.Time, maxAge time.Duration) (found *Record, why string, err error) {
	const none = "there is no pass for it"

	path, err := s.path(of)
	if err != nil {
		return nil, "", err
	}

	folder, err := s.openFolder(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, none, nil
	}

	if err != nil {
		return nil, "", cannot("read", path, err)
	}
	defer func() { _ = folder.Close() }()

	lock, err := s.use(folder)
	if err != nil {
		return nil, "", cannot("lock", path, err)
	}

	defer func() {
		if found == nil {
			release(lock)
		} else {
			s.hold(path, lock)
		}
	}()

	text, err := s.read(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, none, nil
	}

	var record *Record
	if err == nil {
		record, err = decode(text, of)
	}

	switch {
	case err != nil:
		return nil, fmt.Sprintf("its saved result cannot be used: %v", err), nil
	case !record.Passed:
		return nil, "it did not pass the last time", nil
	case record.Started.After(now):
		return nil, "its pass is dated in the future", nil
	case now.Sub(record.Started) >= maxAge:
		return nil, "its pass is too old", nil
	default:
		return record, "", nil
	}
}

func (s *Store) read(folder *os.Root) ([]byte, error) {
	seen, err := folder.Lstat(passName)
	if err != nil {
		return nil, err
	}

	if !seen.Mode().IsRegular() {
		return nil, errors.New("it is not a file")
	}

	s.reached("record looked at")

	// Opening a named pipe that took its place would wait for ever.
	file, err := folder.OpenFile(passName, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	opened, err := file.Stat()
	if err == nil && !os.SameFile(seen, opened) {
		err = errChanged
	}

	if err != nil {
		return nil, err
	}

	text, err := io.ReadAll(io.LimitReader(file, maxRecord+1))
	if err == nil && len(text) > maxRecord {
		err = errors.New("it is too large")
	}

	return text, err
}

// Attempt is one run of a check, from the decision to run it until its result is known.
type Attempt struct {
	store *Store
	of    fingerprint.Fingerprint
	path  string
	// mark is the name of a file that is there while the attempt may save a pass.
	mark string
	// lock keeps the folder from being tidied away until the attempt ends.
	lock *os.File
}

// Begin deletes the saved result for a fingerprint, which must happen before the check
// runs. It returns when no power loss can bring that result back. After an error the check
// must not run, because its old pass may still be there.
//
// It also makes every attempt that began earlier unable to save, in any womm.
func (s *Store) Begin(of fingerprint.Fingerprint) (*Attempt, error) {
	path, err := s.path(of)
	if err != nil {
		return nil, err
	}

	attempt := &Attempt{store: s, of: of, path: path}

	if err := attempt.begin(); err != nil {
		return nil, fmt.Errorf("womm did not run the check, because it could not make sure that no old pass of it is left: %w", err)
	}

	return attempt, nil
}

// begin gives the attempt a new mark, and leaves nothing else. It tries again when somebody
// has tidied the folder away in between.
func (a *Attempt) begin() (err error) {
	for range tries {
		if err = a.tryToBegin(); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	return err
}

func (a *Attempt) tryToBegin() error {
	a.mark = "run-" + rand.Text()

	// This makes nothing behind a link that takes the place of the last folder.
	if err := os.MkdirAll(a.path, folderMode); err != nil {
		return cannot("write in", a.path, err)
	}

	folder, err := a.store.openFolder(a.path)
	if err != nil {
		return cannot("read", a.path, err)
	}
	defer func() { _ = folder.Close() }()

	a.lock, err = a.store.use(folder)
	if err != nil {
		return cannot("lock", a.path, err)
	}

	a.store.reached("folder locked")

	// The mark comes before the rest, so that of two attempts that begin at once, at least
	// one sees the other. It cannot be made in a folder that was removed.
	mark, err := folder.OpenFile(a.mark, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err == nil {
		err = mark.Close()
	}

	if err != nil {
		a.unlock()

		return cannot("write in", a.path, err)
	}

	a.store.reached("own mark made")

	err = a.clear(folder)
	if err != nil {
		_ = folder.Remove(a.mark)
		a.unlock()

		return cannot("delete from", a.path, err)
	}

	return nil
}

func (a *Attempt) unlock() {
	if a.lock != nil {
		release(a.lock)
	}

	a.lock = nil
}

// clear deletes the pass and all marks but the own one. The marks go first: whoever still
// had one a moment ago has made the pass by now, or never will.
func (a *Attempt) clear(folder *os.Root) error {
	top, err := folder.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = top.Close() }()

	names, err := top.Readdirnames(-1)
	if err != nil {
		return err
	}

	a.store.reached("marks listed")

	for _, name := range names {
		if name != a.mark && name != passName {
			if err := remove(folder, name); err != nil {
				return err
			}
		}
	}

	a.store.reached("marks removed")

	if err := remove(folder, passName); err != nil {
		return err
	}

	a.store.reached("pass removed")

	// Also when nothing was there: whoever removed it may not have come to this.
	if err := a.store.sync(top); err != nil {
		return err
	}

	return a.store.syncItself()
}

// syncItself is for a folder that was removed with an old pass in it and made again. A
// power loss could bring back the old folder instead.
func (s *Store) syncItself() error {
	itself, err := os.Open(s.folder)
	if err != nil {
		return err
	}
	defer func() { _ = itself.Close() }()

	return s.sync(itself)
}

// remove accepts that a folder with something in it stays, because that is never a pass.
func remove(folder *os.Root, name string) error {
	err := folder.Remove(name)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if info, lookErr := folder.Lstat(name); lookErr == nil && info.IsDir() {
		return nil
	}

	return err
}

// Save keeps the result of the attempt, and ends it. It reports false without an error if
// this attempt has lost the right to save a pass, because another one with the same
// fingerprint has begun or has ended without a pass since.
//
// A result that is no pass always counts, as with Discard. After an error in saving one, an
// old pass may still be there. After an error in saving a pass, there is none of this
// attempt. A power loss can take away a result that was saved, but not change it.
func (a *Attempt) Save(record *Record) (bool, error) {
	text, err := record.encode(a.of)
	if err != nil {
		return false, errors.Join(err, a.Discard())
	}

	if !record.Passed {
		err = a.Discard()
		if err == nil {
			err = a.begin()
		}

		if err != nil {
			// A second try must not save a pass.
			a.mark = noMark

			return false, fmt.Errorf("womm did not save that the check %q failed, and a pass of it may still be there: %w", record.Name, err)
		}
	}

	defer a.unlock()

	folder, err := a.store.openFolder(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, notSaved(record, cannot("read", a.path, err))
	}
	defer func() { _ = folder.Close() }()

	err = a.publish(folder, text)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		_ = folder.Remove(a.mark)

		return false, notSaved(record, cannot("write in", a.path, err))
	}

	if a.lock != nil {
		a.store.hold(a.path, a.lock)
		a.lock = nil
	}

	return true, nil
}

func notSaved(record *Record, err error) error {
	return fmt.Errorf("womm did not save the result of the check %q, so it runs again next time: %w", record.Name, err)
}

// publish writes into the mark and never makes it anew. If the mark is gone, either the
// opening or the renaming fails with fs.ErrNotExist.
func (a *Attempt) publish(folder *os.Root, text []byte) error {
	file, err := folder.OpenFile(a.mark, os.O_WRONLY, 0)
	if err != nil {
		return err
	}

	a.store.reached("mark opened")

	_, err = file.Write(text)
	if err == nil {
		err = a.store.sync(file)
	}

	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}

	a.store.reached("record written")

	return folder.Rename(a.mark, passName)
}

// Discard ends an attempt that did not end in a pass, whatever the reason. It deletes what
// Begin deletes, because an attempt that began later may have saved a pass by now, and it
// makes every other attempt unable to save. After an error an old pass may still be there.
//
// It writes nothing, so that it also works on a full disk.
func (a *Attempt) Discard() error {
	a.mark = noMark

	defer a.unlock()

	folder, err := a.store.openFolder(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		// Whoever tidied it away did not sync.
		err = a.store.syncItself()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	} else if err == nil {
		defer func() { _ = folder.Close() }()

		err = a.clear(folder)
	}

	if err != nil {
		return fmt.Errorf("the check did not pass, and an old pass of it may still be there: %w", cannot("delete from", a.path, err))
	}

	return nil
}

// openFolder opens the folder of a fingerprint, and follows no link in its place, because
// womm deletes what it finds there. The folder of all passes may be a link. The dots make it
// fail, and not wait, for a named pipe. It looks again when somebody has tidied the folder
// away and somebody else has made it again.
func (s *Store) openFolder(path string) (folder *os.Root, err error) {
	for range tries {
		if folder, err = s.tryToOpen(path); !errors.Is(err, errChanged) {
			break
		}
	}

	return folder, err
}

func (s *Store) tryToOpen(path string) (*os.Root, error) {
	store, err := os.OpenRoot(filepath.Dir(path) + "/.")
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()

	name := filepath.Base(path)

	seen, err := store.Lstat(name)
	if err != nil {
		return nil, err
	}

	if !seen.IsDir() {
		return nil, errors.New("it is a link or a file")
	}

	s.reached("folder looked at")

	folder, err := store.OpenRoot(name + "/.")
	if err != nil {
		return nil, err
	}

	// A link may have taken its place since.
	opened, err := folder.Stat(".")
	if err == nil && !os.SameFile(seen, opened) {
		err = errChanged
	}

	if err != nil {
		_ = folder.Close()

		return nil, err
	}

	return folder, nil
}

func cannot(do, path string, err error) error {
	return fmt.Errorf("womm cannot %s its folder %q: %w. Make sure that it is a folder in which you may read and write and that the disk is not full, or remove it, and womm makes it again", do, path, err)
}

// path needs only the fingerprint, whose text is 64 characters from 0 to f. The name of the
// check has no part in it: under two names it is still the same check.
func (s *Store) path(of fingerprint.Fingerprint) (string, error) {
	if of.IsZero() {
		return "", errors.New("womm asked for a pass without a fingerprint. " + fault)
	}

	return filepath.Join(s.folder, of.String()), nil
}
