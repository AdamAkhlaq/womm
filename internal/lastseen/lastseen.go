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
	// maxRecord bounds the memory that a record takes. A list of 50,000 files has about 10 MB.
	maxRecord = 32 << 20

	// maxPaths is how many paths of a kind a Difference names.
	maxPaths = 10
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

// Store has the records of one project, which all its worktrees share.
type Store struct {
	folder string
	write  func(path string, content []byte) error
	// limit is maxRecord, and less in tests.
	limit int
}

// New makes the folder for the records if it is missing.
func New(files *storage.Storage) (*Store, error) {
	folder, err := files.LastSeenDir()
	if err != nil {
		return nil, err
	}

	return &Store{folder: folder, write: files.WriteFile, limit: maxRecord}, nil
}

// Save replaces what the check's record says. The caller holds the lock of the working
// folder, as for every use of storage.WriteFile. After an error womm may explain less or
// compare with an earlier run, so it is only worth a warning.
func (s *Store) Save(check string, sight *Sight) error {
	text, err := encode(check, sight, s.limit)
	if err != nil {
		return fmt.Errorf("womm could not note what the check %q saw: %w. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", check, err)
	}

	return s.write(s.path(check), text)
}

// Compare says what changed between the most recent run and what the check sees now. The
// lists of files are not changed.
func (s *Store) Compare(check string, parts *fingerprint.Check, files fingerprint.Files) Difference {
	text, err := read(s.path(check), s.limit)
	if errors.Is(err, fs.ErrNotExist) {
		return Difference{Unknown: "womm has not seen a check with this name before"}
	}

	var before *record
	if err == nil {
		before, err = decode(text, check)
	}

	if err != nil {
		return Difference{Unknown: fmt.Sprintf("what womm noted at the last run cannot be used: %v", err)}
	}

	changed := changedParts(&before.Parts, parts)
	if len(changed) == len(partsOf(parts)) {
		return Difference{Unknown: "every part is different, as after an upgrade of womm that makes fingerprints in another way"}
	}

	found := Difference{At: before.At, Womm: before.Womm, Parts: changed}
	if slices.Contains(changed, Files) && before.Files != nil && files != nil {
		found.Files = changedFiles(before.Files, files)
	}

	return found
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

func changedFiles(before []file, now fingerprint.Files) *FileChanges {
	var added, removed, changed []string

	old := make(map[string]file, len(before))
	for _, was := range before {
		old[string(was.Path)] = was
	}

	for _, is := range now {
		was, found := old[is.Path]
		delete(old, is.Path)

		switch {
		case !found:
			added = append(added, is.Path)
		case was != file{Path: was.Path, Mode: is.Mode, Kind: is.Kind, Hash: is.Hash, Written: is.Written}:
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
		err = errors.New("it is too large")
	}

	return text, err
}
