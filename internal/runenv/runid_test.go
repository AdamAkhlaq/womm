package runenv

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
)

func TestNewRunID(t *testing.T) {
	t.Parallel()

	safe := regexp.MustCompile(`^[a-z][a-z0-9]{12}$`)
	seen := map[string]bool{}

	for range 20_000 {
		id, err := NewRunID()
		if err != nil {
			t.Fatal(err)
		}

		if !safe.MatchString(id) || !runIDPattern.MatchString(id) {
			t.Fatalf("%q is not a letter and 12 lowercase letters and digits", id)
		}

		if seen[id] {
			t.Fatalf("%q was made twice", id)
		}

		seen[id] = true
	}
}

func TestRunIDUsesEveryRandomByte(t *testing.T) {
	t.Parallel()

	source := []byte{0, 1, 25, 26, 31, 32, 255, 0, 0, 0, 0, 2}
	// A source may hand out fewer bytes than it was asked for.
	id, err := newRunID(iotest.OneByteReader(bytes.NewReader(source)))
	if want := "rabz27a7aaaac"; err != nil || id != want {
		t.Errorf("got %q, %v, want %q", id, err, want)
	}
}

func TestRunIDCharactersAreEquallyLikely(t *testing.T) {
	t.Parallel()

	counts := map[byte]int{}

	for value := range 256 {
		id, err := newRunID(bytes.NewReader(bytes.Repeat([]byte{byte(value)}, runIDRandom)))
		if err != nil {
			t.Fatal(err)
		}

		counts[id[1]]++
	}

	if len(counts) != 32 {
		t.Errorf("%d different characters, want 32", len(counts))
	}

	for char, count := range counts {
		if count != 8 {
			t.Errorf("%c stands for %d byte values, want 8", char, count)
		}
	}
}

func TestRunIDNeedsRandomness(t *testing.T) {
	t.Parallel()

	broken := errors.New("no entropy")

	for name, test := range map[string]struct {
		source io.Reader
		want   error
	}{
		"failing at once":  {iotest.ErrReader(broken), broken},
		"failing part way": {io.MultiReader(strings.NewReader("12345678901"), iotest.ErrReader(broken)), broken},
		"empty":            {strings.NewReader(""), io.EOF},
		"ending too soon":  {strings.NewReader("12345678901"), io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			id, err := newRunID(test.source)
			if id != "" || !errors.Is(err, test.want) {
				t.Errorf("got %q, %v, want no id and %v", id, err, test.want)
			}
		})
	}
}
