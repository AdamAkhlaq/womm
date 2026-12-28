package runenv

import (
	"crypto/rand"
	"fmt"
	"io"
	"regexp"
)

const (
	// runIDAlphabet has 32 characters, so 5 bits of a random byte pick one of
	// them with equal chance.
	runIDAlphabet = "abcdefghijklmnopqrstuvwxyz234567"
	runIDRandom   = 12
)

var runIDPattern = regexp.MustCompile(`^r[a-z2-7]{12}$`)

// NewRunID makes the id of a new run: the letter r and 12 random lowercase
// letters and digits. It can be used as a database name as it stands.
func NewRunID() (string, error) {
	return newRunID(rand.Reader)
}

func newRunID(random io.Reader) (string, error) {
	characters := make([]byte, runIDRandom)
	if _, err := io.ReadFull(random, characters); err != nil {
		return "", fmt.Errorf("womm could not make a run id, because the system's source of random numbers failed: %w. Try again, and restart the machine if it keeps failing", err)
	}

	for i, char := range characters {
		characters[i] = runIDAlphabet[int(char)%len(runIDAlphabet)]
	}

	return "r" + string(characters), nil
}
