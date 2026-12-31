// Package lastseen remembers what the most recent run saw of each check, so that womm can
// say what has changed since. It only explains. Whether a check runs is decided by
// internal/passes, and nothing that this package returns could be used for that. The
// reasons are in docs/decisions/2026-12-30-last-seen.md.
package lastseen

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/storage"
)

const (
	// maxRecord bounds the memory that a record or a list takes. A list of 50,000 files has
	// about 10 MB.
	maxRecord = 32 << 20

	// maxPaths is how many paths of a kind a Difference names.
	maxPaths = 10

	folderMode = 0o700
)

// Sight is what a run saw of a check, whatever came of it.
type Sight struct {
	Parts fingerprint.Check
	// Files has the files of the check, in any order. A list that is nil is not known.
	Files fingerprint.Files
	At    time.Time
	// Womm is the version of womm that ran.
	Womm string
}

// Part is one of those that a check's fingerprint is made of.
type Part string

// The parts are in the order in which a Difference has them.
const (
	Definition  Part = "definition"
	Files       Part = "files"
	Setup       Part = "setup"
	Versions    Part = "versions"
	Machine     Part = "machine"
	Environment Part = "environment"
	Copied      Part = "copied files"
)

// Difference is what changed since the most recent run.
type Difference struct {
	// Unknown says for the user why womm cannot tell. It is empty if it can, and otherwise
	// the rest is not set.
	Unknown string

	// At and Womm are those of the most recent run.
	At   time.Time
	Womm string

	// Parts has those that changed, and is empty if nothing did.
	Parts []Part
	// Files is nil unless the files changed and both lists are known.
	Files *FileChanges
}

// FileChanges says which files changed.
type FileChanges struct {
	Added   Paths
	Removed Paths
	// Changed is for another content, mode or kind.
	Changed Paths
}

// Paths has the number of paths, and the first ten in the order of their bytes. A path can
// hold anything but a zero byte, so a message has to quote it.
type Paths struct {
	Count int
	First []string
}

// Store has the records of one project, which all its worktrees share. Each run makes one
// for all its checks, and uses it for one thing at a time.
type Store struct {
	folder string
	// lists is the folder of the lists of files. Checks that see the same files share one.
	lists string
	write func(path string, content []byte) error
	// changed is true if a record may have named a list that it does not name now.
	changed bool
	// pauses is how often the Store may still wait for the lock on the lists.
	pauses int

	// The rest is replaced in tests.

	// limit is maxRecord.
	limit int
	// pause is called between two tries to lock the lists.
	pause func()
	// reached is called at each point where a test does what another womm could do.
	reached func(point string)
}

// New makes the folder for the records if it is missing.
func New(files *storage.Storage) (*Store, error) {
	folder, err := files.LastSeenDir()
	if err != nil {
		return nil, err
	}

	return &Store{folder: folder, lists: folder + "-files", write: files.WriteFile, pauses: maxPauses, limit: maxRecord, pause: pause, reached: func(string) {}}, nil
}

// Save replaces what the check's record says. The caller holds the lock of the working
// folder, as for every use of storage.WriteFile. After an error womm may explain less or
// compare with an earlier run, so it is only worth a warning.
//
// The list of the files is only written if it is not there yet. Call Finish after the last
// check.
func (s *Store) Save(check string, sight *Sight) error {
	if sight.Parts.Files.IsZero() {
		return cannotNote(check, errors.New("there is no fingerprint of its files"))
	}

	old, err := s.save(check, sight)
	if old == nil || old.Parts.Files != sight.Parts.Files {
		s.changed = true
	}

	return err
}

// Finish removes the lists that no record names, if what was saved can have left one.
func (s *Store) Finish() {
	if s.changed {
		s.changed = false
		s.removeLists()
	}
}

func cannotNote(check string, err error) error {
	return fmt.Errorf("womm could not note what the check %q saw: %w. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", check, err)
}

// save returns the record that was there before, or nil if there was none to use.
func (s *Store) save(check string, sight *Sight) (old *record, err error) {
	if err = os.MkdirAll(s.lists, folderMode); err != nil {
		return nil, s.cannotUse(err)
	}

	folder, err := s.lock(syscall.LOCK_SH)
	if err != nil {
		return nil, s.cannotUse(err)
	}
	defer unlock(folder)

	listed, err := s.saveList(sight.Parts.Files, sight.Files)
	if err != nil {
		return nil, err
	}

	s.reached("list saved")

	text, err := encode(check, sight, listed)
	if err != nil {
		return nil, cannotNote(check, err)
	}

	if before, readErr := read(s.path(check), s.limit); readErr == nil {
		old, _ = decode(before)
	}

	return old, s.write(s.path(check), text)
}

func (s *Store) cannotUse(err error) error {
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return fmt.Errorf("another womm has kept the folder %q locked for about a second. If one was stopped with Ctrl-Z, let it go on or end it", s.lists)
	}

	return fmt.Errorf("womm cannot use its folder %q: %w. Make sure that it is a folder and not a link and that you may read and write there, or remove it, and womm makes it again", s.lists, err)
}

// Compare says what changed between the most recent run and what the check sees now. The
// lists of files are not changed.
func (s *Store) Compare(check string, parts *fingerprint.Check, files fingerprint.Files) Difference {
	// Without the lock the list may be removed after the record was read. Then nothing is
	// known, so an error does not matter.
	if folder, err := s.lock(syscall.LOCK_SH); err == nil {
		defer unlock(folder)
	}

	text, err := read(s.path(check), s.limit)
	if errors.Is(err, fs.ErrNotExist) {
		return Difference{Unknown: "womm has not seen a check with this name before"}
	}

	var before *record
	if err == nil {
		before, err = decode(text)
	}

	if err == nil && string(before.Check) != check {
		err = errors.New("it belongs to another check")
	}

	if err != nil {
		return cannotTell(err)
	}

	s.reached("record read")

	changed := changedParts(&before.Parts, parts)
	if len(changed) == len(partsOf(parts)) {
		return Difference{Unknown: "every part is different, as after an upgrade of womm that makes fingerprints in another way"}
	}

	found := Difference{At: before.At, Womm: before.Womm, Parts: changed}
	if slices.Contains(changed, Files) && before.Listed && files != nil {
		list, err := s.readList(before.Parts.Files)
		if err != nil {
			return cannotTell(err)
		}

		found.Files = changedFiles(list, files)
	}

	return found
}

func cannotTell(err error) Difference {
	return Difference{Unknown: fmt.Sprintf("what womm noted at the last run cannot be used: %v", err)}
}

type namedPart struct {
	name Part
	hash fingerprint.Fingerprint
}

func partsOf(check *fingerprint.Check) []namedPart {
	return []namedPart{
		{Definition, check.Definition},
		{Files, check.Files},
		{Setup, check.Setup},
		{Versions, check.Versions},
		{Machine, check.Machine},
		{Environment, check.Environment},
		{Copied, check.Copied},
	}
}

func changedParts(before, now *fingerprint.Check) []Part {
	var changed []Part

	old := partsOf(before)
	for i, part := range partsOf(now) {
		if part.hash != old[i].hash {
			changed = append(changed, part.name)
		}
	}

	return changed
}

func changedFiles(before, now fingerprint.Files) *FileChanges {
	var added, removed, changed []string

	old := make(map[string]fingerprint.File, len(before))
	for _, was := range before {
		old[was.Path] = was
	}

	for _, is := range now {
		was, found := old[is.Path]
		delete(old, is.Path)

		switch {
		case !found:
			added = append(added, is.Path)
		case was != is:
			changed = append(changed, is.Path)
		}
	}

	for path := range old {
		removed = append(removed, path)
	}

	return &FileChanges{Added: firstOf(added), Removed: firstOf(removed), Changed: firstOf(changed)}
}

func firstOf(paths []string) Paths {
	slices.Sort(paths)

	return Paths{Count: len(paths), First: slices.Clone(paths[:min(len(paths), maxPaths)])}
}

// path ends in a hash, so that no name of a check can lead elsewhere, be too long, or meet
// another one on a disk that ignores capitals.
func (s *Store) path(check string) string {
	sum := sha256.Sum256([]byte(check))

	return filepath.Join(s.folder, hex.EncodeToString(sum[:]))
}

// read follows no link and does not wait for a named pipe.
func read(path string, limit int) ([]byte, error) {
	opened, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // The name is a hash in womm's own folder.
	if err != nil {
		return nil, err
	}
	defer func() { _ = opened.Close() }()

	info, err := opened.Stat()
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a file")
	}

	text, err := io.ReadAll(io.LimitReader(opened, int64(limit)+1))
	if err == nil && len(text) > limit {
		err = errTooLarge
	}

	return text, err
}
