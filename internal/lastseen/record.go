package lastseen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// format starts every record. Its number is raised with every change to what a record holds
// or means.
const format = "womm last seen 1\n"

var errDamaged = errors.New("it is damaged")

// record is what lies on the disk as JSON, after the format and a hash.
type record struct {
	Check text
	At    time.Time
	Womm  string
	Parts fingerprint.Check
	// Files is null if they are not known.
	Files []file
}

type file struct {
	Path    text
	Mode    string
	Kind    string
	Hash    string
	Written string
}

// text keeps every byte, which a string in JSON does not if it is not UTF-8.
type text string

func (t text) MarshalText() ([]byte, error) {
	quoted := strconv.Quote(string(t))

	return []byte(quoted[1 : len(quoted)-1]), nil
}

func (t *text) UnmarshalText(quoted []byte) error {
	read, err := strconv.Unquote(`"` + string(quoted) + `"`)
	*t = text(read)

	return err
}

func encode(check string, sight *Sight, limit int) ([]byte, error) {
	made := record{Check: text(check), At: sight.At, Womm: sight.Womm, Parts: sight.Parts}

	if sight.Files != nil {
		made.Files = make([]file, 0, len(sight.Files))
	}

	for _, seen := range sight.Files {
		made.Files = append(made.Files, file{Path: text(seen.Path), Mode: seen.Mode, Kind: seen.Kind, Hash: seen.Hash, Written: seen.Written})
	}

	content, err := json.Marshal(made)
	sealed := seal(content)

	if err == nil && len(sealed) > limit {
		// The parts still say that the files changed.
		made.Files = nil
		content, err = json.Marshal(made)
		sealed = seal(content)
	}

	return sealed, err
}

// seal puts the format and a hash before the content. A record without the right hash was
// cut short or damaged.
func seal(content []byte) []byte {
	return slices.Concat(fmt.Appendf(nil, "%s%x\n", format, sha256.Sum256(content)), content)
}

func decode(sealed []byte, check string) (*record, error) {
	if !bytes.HasPrefix(sealed, []byte(format)) {
		return nil, errors.New("it is damaged or comes from another version of womm")
	}

	start := len(seal(nil))
	if len(sealed) < start || !bytes.Equal(seal(sealed[start:]), sealed) {
		return nil, errDamaged
	}

	var read record
	if json.Unmarshal(sealed[start:], &read) != nil {
		return nil, errDamaged
	}

	if string(read.Check) != check {
		return nil, errors.New("it belongs to another check")
	}

	return &read, nil
}
