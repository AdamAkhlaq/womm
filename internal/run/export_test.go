package run

import (
	"context"
	"crypto/sha256"
)

// ChooseFetching is Choose with another way to fetch the base.
var ChooseFetching = chooseFetching

// SetupFiles is what the setup fingerprint covers of the snapshot.
var SetupFiles = (*Subject).setupFiles

// Copied prepares a clean copy and returns the path and the SHA-256 of each copy file.
func Copied(ctx context.Context, s *Subject) (map[string][sha256.Size]byte, error) {
	made, err := s.prepare(ctx)
	if err != nil {
		return nil, err
	}

	sums := map[string][sha256.Size]byte{}
	for i := range made.copied {
		sums[made.copied[i].Path] = made.copied[i].sum
	}

	return sums, nil
}
