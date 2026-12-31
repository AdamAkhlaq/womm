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

// The formats start every record and every list. The number of one is raised with every
// change to what it holds or means.
const (
	recordFormat = "womm last seen 2\n"
	listFormat   = "womm last seen files 1\n"
)

var (
	errTooLarge    = errors.New("it is too large")
	errDamaged     = errors.New("it is damaged")
	errDamagedList = errors.New("its list of files is damaged")
)

// record is what lies on the disk as JSON, after the format and a hash.
type record struct {
	Check text
	At    time.Time
	Womm  string
	Parts fingerprint.Check
	// Listed is true if the files are in the list that Parts.Files is the name of. It is
	// false if they are not known.
	Listed bool
}

// file is an entry of a list. A list is JSON too, after its format, its name and a hash.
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

func encode(check string, sight *Sight, listed bool) ([]byte, error) {
	content, err := json.Marshal(record{Check: text(check), At: sight.At, Womm: sight.Womm, Parts: sight.Parts, Listed: listed})

	return seal(recordFormat, content), err
}

func encodeList(header string, files fingerprint.Files) ([]byte, error) {
	list := make([]file, 0, len(files))
	for _, seen := range files {
		list = append(list, file{Path: text(seen.Path), Mode: seen.Mode, Kind: seen.Kind, Hash: seen.Hash, Written: seen.Written})
	}

	content, err := json.Marshal(list)

	return seal(header, content), err
}

// listHeader has the name of the list, so that one cannot be taken for another.
func listHeader(name fingerprint.Fingerprint) string { return listFormat + name.String() + "\n" }

// seal puts a header and a hash before the content. What has not the right hash was cut
// short or damaged.
func seal(header string, content []byte) []byte {
	return slices.Concat(sealOf(header, content), content)
}

func sealOf(header string, content []byte) []byte {
	return fmt.Appendf(nil, "%s%x\n", header, sha256.Sum256(content))
}

func unseal(header string, sealed []byte) ([]byte, error) {
	if !bytes.HasPrefix(sealed, []byte(header)) {
		return nil, errors.New("it is damaged or comes from another version of womm")
	}

	start := len(sealOf(header, nil))
	if len(sealed) < start || !bytes.HasPrefix(sealed, sealOf(header, sealed[start:])) {
		return nil, errDamaged
	}

	return sealed[start:], nil
}

func decode(sealed []byte) (*record, error) {
	content, err := unseal(recordFormat, sealed)
	if err != nil {
		return nil, err
	}

	var read record
	if json.Unmarshal(content, &read) != nil {
		return nil, errDamaged
	}

	return &read, nil
}
