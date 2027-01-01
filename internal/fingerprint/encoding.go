package fingerprint

import (
	"crypto/sha256"
	"encoding/binary"
)

// formatVersion is womm's pass format version. Raise it whenever the same input
// gives other bytes, or when fingerprints made before must not match any more. No
// older pass or setup cache is used after that.
const formatVersion = 3

// encoding is the text that is hashed. Each kind of it, named by its label, has a
// fixed order of fields, and each field says how long it is before it says what it
// holds. So the text can be read back in one way only, and two inputs that differ
// never have the same one.
type encoding []byte

func newEncoding(label string) encoding {
	var e encoding

	e.text("womm")
	e.number(formatVersion)
	e.text(label)

	return e
}

func (e *encoding) number(n uint64) {
	*e = binary.BigEndian.AppendUint64(*e, n)
}

func (e *encoding) count(n int) {
	e.number(uint64(n)) //nolint:gosec // A length is never negative.
}

func (e *encoding) text(text string) {
	e.count(len(text))
	*e = append(*e, text...)
}

// texts keeps the order, which counts.
func (e *encoding) texts(list []string) {
	e.count(len(list))

	for _, text := range list {
		e.text(text)
	}
}

func (e *encoding) flag(set bool) {
	if set {
		e.number(1)
	} else {
		e.number(0)
	}
}

func (e *encoding) fingerprint() Fingerprint {
	return Fingerprint{sum: sha256.Sum256(*e)}
}

// part is one of those that a fingerprint is made of.
type part struct {
	label  string
	result *Fingerprint
	encode func() (encoding, error)
}

// join fills in the result of each part and returns the fingerprint of them all.
func join(label string, parts []part) (Fingerprint, error) {
	whole := newEncoding(label)

	for _, part := range parts {
		encoded, err := part.encode()
		if err != nil {
			return Fingerprint{}, err
		}

		*part.result = encoded.fingerprint()

		whole.text(part.label)
		whole.text(string(part.result.sum[:]))
	}

	return whole.fingerprint(), nil
}
