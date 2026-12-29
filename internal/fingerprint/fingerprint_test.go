package fingerprint

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseReadsWhatStringReturned(t *testing.T) {
	t.Parallel()

	made := setupOf(t, example())

	read, err := Parse(made.Fingerprint.String())
	if err != nil {
		t.Fatal(err)
	}

	if read != made.Fingerprint {
		t.Errorf("got %s, want %s", read, made.Fingerprint)
	}

	if read == made.Files {
		t.Error("a fingerprint equals another one")
	}

	// A caller that forgot to make one must not get a key for a cache.
	if text := (Fingerprint{}).String(); text != "no fingerprint" {
		t.Errorf("the zero value is shown as %q", text)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	good := setupOf(t, example()).Fingerprint.String()

	for name, text := range map[string]string{
		"nothing":                   "",
		"one character short":       good[1:],
		"one character more":        good + "0",
		"twice the length":          good + good,
		"capitals":                  strings.Repeat("AB", 32),
		"another letter":            "g" + good[1:],
		"a line break at the end":   good + "\n",
		"a space in front":          " " + good[1:],
		"SHA-1":                     good[:40],
		"the bytes themselves":      strings.Repeat("\x01", 32),
		"the text of the zero one":  Fingerprint{}.String(),
		"the bytes of the zero one": strings.Repeat("0", 64),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			read, err := Parse(text)
			if err != ErrMalformed { //nolint:errorlint // It must not be wrapped with the text.
				t.Errorf("got %v, want ErrMalformed", err)
			}

			if read != (Fingerprint{}) {
				t.Errorf("got the fingerprint %s with an error", read)
			}
		})
	}
}

// Another package could otherwise make a fingerprint from anything by a conversion
// or by setting a field.
func TestFingerprintCannotBeMadeElsewhere(t *testing.T) {
	t.Parallel()

	kind := reflect.TypeFor[Fingerprint]()
	if kind.Kind() != reflect.Struct {
		t.Fatalf("a Fingerprint is a %s, which other types convert to", kind.Kind())
	}

	for field := range kind.Fields() {
		if field.IsExported() {
			t.Errorf("the field %s is exported", field.Name)
		}
	}
}
