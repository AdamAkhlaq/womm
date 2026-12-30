package run

import (
	"context"
	"crypto/sha256"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// ChooseFetching is Choose with another way to fetch the base.
var ChooseFetching = chooseFetching

// SetupFiles is what the setup fingerprint covers of the snapshot.
var SetupFiles = (*Subject).setupFiles

// Prepared prepares a clean copy. It returns the files with their content there, and
// the path and the SHA-256 of each copy file.
func Prepared(ctx context.Context, s *Subject, files fingerprint.Files) (fingerprint.Files, map[string][sha256.Size]byte, error) {
	made, err := s.prepare(ctx)
	if err != nil {
		return nil, nil, err
	}

	files, err = withContent(files, made.folder.Written)

	sums := map[string][sha256.Size]byte{}
	for i := range made.copied {
		sums[made.copied[i].Path] = made.copied[i].sum
	}

	return files, sums, err
}
