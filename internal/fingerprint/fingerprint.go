// Package fingerprint turns what a result depends on into hashes, so that womm
// can tell whether an earlier result still holds. It only takes values and returns
// hashes, and reads nothing by itself. What counts, and why, is in
// docs/decisions/2026-12-29-setup-fingerprint.md and, for a check, in
// docs/decisions/2026-12-30-check-fingerprint.md.
package fingerprint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
)

// ErrMalformed means that a text is not a fingerprint. The text is not repeated,
// because it can be anything.
var ErrMalformed = errors.New("this is not a fingerprint, which has 64 characters from 0 to 9 and a to f. Do not use what it was stored with, and make that again")

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Fingerprint is a SHA-256 made by this package. Two of them can be compared with
// ==. The zero value is none, and its text is neither a key nor accepted by Parse.
type Fingerprint struct {
	sum [sha256.Size]byte
}

// Parse reads what String returned. The error is ErrMalformed.
func Parse(text string) (Fingerprint, error) {
	var read Fingerprint

	if !sha256Pattern.MatchString(text) {
		return Fingerprint{}, ErrMalformed
	}

	if _, err := hex.Decode(read.sum[:], []byte(text)); err != nil || read.IsZero() {
		return Fingerprint{}, ErrMalformed
	}

	return read, nil
}

// String returns 64 lowercase hexadecimal characters.
func (f Fingerprint) String() string {
	if f.IsZero() {
		return "no fingerprint"
	}

	return hex.EncodeToString(f.sum[:])
}

// IsZero reports whether f is none. A reader of stored fingerprints must ask,
// because encoding/json leaves the zero value for null and for a missing field.
func (f Fingerprint) IsZero() bool { return f == Fingerprint{} }

// MarshalText returns what String does, and an error for the zero value.
func (f Fingerprint) MarshalText() ([]byte, error) {
	if f.IsZero() {
		return nil, refuse("there is none to store")
	}

	return []byte(f.String()), nil
}

// UnmarshalText does what Parse does.
func (f *Fingerprint) UnmarshalText(text []byte) error {
	read, err := Parse(string(text))
	if err == nil {
		*f = read
	}

	return err
}

// InputError means that no fingerprint was made, because the caller gave something
// that is missing or cannot be right. Nobody can cause one by what they write in
// womm.yml or set in their shell.
type InputError struct {
	// Problem says what is wrong. It never holds the value of a variable or
	// anything about the content of a file.
	Problem string
}

func (e *InputError) Error() string {
	return "womm could not make a fingerprint: " + e.Problem +
		". This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues"
}

func refuse(format string, args ...any) error {
	return &InputError{Problem: fmt.Sprintf(format, args...)}
}
