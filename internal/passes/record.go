package passes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
)

// formatVersion is raised with every change to what a record holds or means. A record of
// another version is not used.
const formatVersion = 2

var (
	errDamaged = errors.New("it is damaged")

	objectPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Record is the result of one run of a check. It has hashes and never the value of a
// variable or the content of a file, but for what an advisory check prints of them that
// womm cannot know for a secret.
type Record struct {
	// Name is the name that the check had in the config. It is for people. A check with
	// another name and the same fingerprint may use the record.
	Name string
	// Check is the fingerprint of the check and of each part of it.
	Check fingerprint.Check
	// Passed is false for an advisory check that failed. Such a result never counts as a
	// pass, also if the check is no longer advisory.
	Passed bool

	// Tree and Commit are the snapshot's. Base is the commit that it was merged with, and
	// empty without one.
	Tree   string
	Commit string
	Base   string

	// Started is when the command really started, from which the age is measured.
	Started time.Time
	Took    time.Duration
	// Womm is the version of womm that ran it.
	Womm string
	// Output is nil for a check that was not advisory when it ran.
	Output *Output
}

// stored is a record as it lies on the disk.
type stored struct {
	Version int
	Record
	// Output goes before that of the Record, which JSON has no text of.
	Output *storedOutput
}

// encode makes sure that a reader accepts the text.
func (r *Record) encode(of fingerprint.Fingerprint) ([]byte, error) {
	record := *r
	record.Started = record.Started.UTC()

	text, err := json.Marshal(stored{Version: formatVersion, Record: record, Output: r.Output.stored()})
	text = seal(text)

	if err == nil && len(text) > maxRecord {
		err = errors.New("it is too large")
	}

	if err == nil {
		_, err = decode(text, of)
	}

	if err != nil {
		return nil, fmt.Errorf("womm made a result of the check %q that it could not use later: %w. "+fault, r.Name, err)
	}

	return text, nil
}

// seal puts a hash before a text, because a damaged date would still be a date.
func seal(text []byte) []byte {
	sum := sha256.Sum256(text)

	return append([]byte(hex.EncodeToString(sum[:])+"\n"), text...)
}

// decode accepts only what encode returns for this fingerprint, to the last byte.
func decode(text []byte, of fingerprint.Fingerprint) (*Record, error) {
	_, content, _ := bytes.Cut(text, []byte("\n"))

	var read stored
	if !bytes.Equal(seal(content), text) || json.Unmarshal(content, &read) != nil {
		return nil, errDamaged
	}

	if read.Version != formatVersion {
		return nil, fmt.Errorf("it is of version %d, and this womm uses version %d", read.Version, formatVersion)
	}

	// Go also accepts a field that is unknown, missing, there twice or spelled in capitals.
	// Encoding fails for a fingerprint that is zero.
	again, err := json.Marshal(read)
	if err != nil || !bytes.Equal(again, content) {
		return nil, errDamaged
	}

	r := &read.Record
	if r.Output, err = read.Output.output(); err != nil {
		return nil, err
	}

	switch {
	case r.Check.Fingerprint != of:
		return nil, errors.New("it belongs to another fingerprint")
	case !objectPattern.MatchString(r.Tree), !objectPattern.MatchString(r.Commit), r.Base != "" && !objectPattern.MatchString(r.Base),
		r.Started.IsZero(), r.Took < 0, r.Womm == "", r.Name == "":
		return nil, errDamaged
	default:
		return r, nil
	}
}
