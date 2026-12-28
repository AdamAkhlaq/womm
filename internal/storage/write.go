package storage

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteFile writes a file in womm's folder so that a reader finds the old
// content or the new, whole, and never a mixture. It makes the file's folder if
// it is missing, and leaves nothing behind when it fails. It refuses a path that
// is not in womm's folder, but follows links below that folder.
//
// The content is on the disk before the file appears under its name, but the
// name itself may not survive a power loss. The old content can then come back.
func (s *Storage) WriteFile(path string, content []byte) error {
	if relative, err := filepath.Rel(s.root, path); err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("womm tried to write %q, which is outside its own folder %q. This is a fault in womm, so please report it", path, s.root)
	}

	if err := os.MkdirAll(filepath.Dir(path), folderMode); err != nil {
		return cannotUse(filepath.Dir(path), err)
	}

	folder, err := s.makeDir("tmp")
	if err != nil {
		return err
	}

	// The working folder's id lets whoever holds its lock tell which files here
	// were left by a crash.
	temporary, err := os.CreateTemp(folder, s.folder+".*")
	if err != nil {
		return cannotUse(folder, err)
	}

	_, err = s.write(temporary, content)
	if err == nil {
		err = s.sync(temporary)
	}

	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}

	if err != nil {
		_ = os.Remove(temporary.Name())

		return fmt.Errorf("womm could not write %q: %w. Make sure that it is not a folder, that you may write there and that the disk is not full, then try again", path, err)
	}

	return nil
}
