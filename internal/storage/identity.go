package storage

import (
	"crypto/sha256"
	"encoding/base32"
	"path/filepath"
	"strings"
)

const (
	maxReadable = 16
	hashLength  = 16
)

func folderID(root string) string {
	return identify(root, filepath.Base(root))
}

func projectID(commonDir string) string {
	name := filepath.Base(commonDir)
	if name == ".git" {
		name = filepath.Base(filepath.Dir(commonDir))
	}

	return identify(commonDir, name)
}

// identify returns a folder name for a path. Only the hash tells paths apart.
// The name in front is for people who look at the folders. The result holds
// nothing but lowercase letters, digits and single dashes between them, so it
// means the same on a file system that ignores case or rewrites Unicode.
func identify(path, name string) string {
	sum := sha256.Sum256([]byte(path))
	hash := strings.ToLower(base32.StdEncoding.EncodeToString(sum[:]))[:hashLength]

	if readable := readable(name); readable != "" {
		return readable + "-" + hash
	}

	return hash
}

func readable(name string) string {
	var kept strings.Builder

	for _, char := range []byte(name) {
		switch {
		case kept.Len() == maxReadable:
			return strings.TrimSuffix(kept.String(), "-")
		case 'a' <= char && char <= 'z', '0' <= char && char <= '9':
			kept.WriteByte(char)
		case 'A' <= char && char <= 'Z':
			kept.WriteByte(char - 'A' + 'a')
		case kept.Len() > 0 && !strings.HasSuffix(kept.String(), "-"):
			kept.WriteByte('-')
		}
	}

	return strings.TrimSuffix(kept.String(), "-")
}
