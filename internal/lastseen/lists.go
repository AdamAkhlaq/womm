package lastseen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// maxPauses bounds the waiting of a Store for a womm that is removing lists, to about a
// second in all.
const maxPauses = 1000

// lock opens the folder of the lists and locks it. Whoever saves a list and the record that
// names it, or reads the two, shares the lock with others. Whoever removes lists needs it
// alone, and does not wait for it. So no list goes between the two.
//
// One that was stopped can keep the lock for ever. Once a Store has waited for as long as it
// may, it tries each further lock only once, so that a run with many checks does not wait for
// each of them.
//
// A link is refused, because womm removes files from the folder. Give the result to unlock.
func (s *Store) lock(how int) (*os.File, error) {
	folder, err := os.OpenFile(s.lists, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}

	for {
		err = syscall.Flock(int(folder.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return folder, nil
		}

		if how == syscall.LOCK_EX || s.pauses <= 0 || (!errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR)) {
			_ = folder.Close()

			return nil, err
		}

		s.pauses--
		s.pause()
	}
}

func pause() { <-time.After(time.Millisecond) }

// unlock ends the lock itself, because closing is not enough: a process that is being
// started has a copy of the folder for a moment.
func unlock(folder *os.File) {
	_ = syscall.Flock(int(folder.Fd()), syscall.LOCK_UN)
	_ = folder.Close()
}

func (s *Store) listPath(name fingerprint.Fingerprint) string {
	return filepath.Join(s.lists, name.String())
}

// saveList writes the list unless it is there already, and reports whether it is there now.
// It is not if the list is unknown or too long.
func (s *Store) saveList(name fingerprint.Fingerprint, files fingerprint.Files) (bool, error) {
	if files == nil {
		return false, nil
	}

	header := listHeader(name)

	// A list that was damaged is written again.
	if text, err := read(s.listPath(name), s.limit); err == nil {
		if _, err := unseal(header, text); err == nil {
			return true, nil
		}
	}

	sealed, err := encodeList(header, files)
	if err != nil || len(sealed) > s.limit {
		return false, err
	}

	return true, s.write(s.listPath(name), sealed)
}

// readList returns a list only if it is the one that the name stands for.
func (s *Store) readList(name fingerprint.Fingerprint) (fingerprint.Files, error) {
	text, err := read(s.listPath(name), s.limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("its list of files is missing")
	}

	if err != nil {
		return nil, fmt.Errorf("its list of files could not be read: %w", err)
	}

	content, err := unseal(listHeader(name), text)
	if err != nil {
		return nil, errDamagedList
	}

	var list []file
	if json.Unmarshal(content, &list) != nil {
		return nil, errDamagedList
	}

	files := make(fingerprint.Files, 0, len(list))
	for _, seen := range list {
		files = append(files, fingerprint.File{Path: string(seen.Path), Mode: seen.Mode, Hash: seen.Hash, Kind: seen.Kind, Written: seen.Written})
	}

	if made, err := nameOf(files); err != nil || made != name {
		return nil, errDamagedList
	}

	return files, nil
}

// nameOf returns the part that a check with these files has. The rest of the check does not
// change it.
func nameOf(files fingerprint.Files) (fingerprint.Fingerprint, error) {
	made, err := fingerprint.OfCheck(&fingerprint.CheckInput{
		Definition: fingerprint.CheckDefinition{Run: "true", Timeout: time.Second},
		Files:      files,
		Setup:      fingerprint.NoSetup(),
		Machine:    fingerprint.Machine{OS: "any", Arch: "any"},
	})

	return made.Files, err
}

// removeLists removes the lists that no record names. If another womm is saving, it leaves
// them all to whoever finds them next. Nothing depends on it but the room that they take, so
// nobody is told of a failure.
func (s *Store) removeLists() {
	folder, err := s.lock(syscall.LOCK_EX)
	if err != nil {
		return
	}
	defer unlock(folder)

	s.reached("lists locked")

	named, err := s.namedLists()
	if err != nil {
		return
	}

	// Files are removed in this folder, also if something else takes its place.
	inside, err := os.OpenRoot(s.lists + "/.")
	if err != nil {
		return
	}
	defer func() { _ = inside.Close() }()

	locked, lockedErr := folder.Stat()
	opened, openedErr := inside.Stat(".")

	if lockedErr != nil || openedErr != nil || !os.SameFile(locked, opened) {
		return
	}

	names, _ := folder.Readdirnames(-1)
	for _, name := range names {
		list, err := fingerprint.Parse(name)
		if err != nil || named[list] {
			continue
		}

		if info, err := inside.Lstat(name); err == nil && info.Mode().IsRegular() {
			_ = inside.Remove(name)
		}
	}
}

// namedLists returns what the records name. One that cannot be used names nothing. After an
// error something may be missing, because a record that is good could not be read.
func (s *Store) namedLists() (map[fingerprint.Fingerprint]bool, error) {
	entries, err := os.ReadDir(s.folder)
	if err != nil {
		return nil, err
	}

	named := map[fingerprint.Fingerprint]bool{}

	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}

		text, err := read(filepath.Join(s.folder, entry.Name()), s.limit)
		if err != nil && !errors.Is(err, errTooLarge) {
			return nil, err
		}

		if found, err := decode(text); err == nil {
			named[found.Parts.Files] = true
		}
	}

	return named, nil
}
