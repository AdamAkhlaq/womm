package passes

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTextOfARecord holds the text, because a change to it needs another formatVersion.
func TestTextOfARecord(t *testing.T) {
	t.Parallel()

	_, path := saved(t)
	want := `{"Version":2,"Name":"unit","Check":{` +
		`"Fingerprint":"` + strings.Repeat("f", 64) + `","Definition":"` + strings.Repeat("1", 64) + `","Files":"` + strings.Repeat("2", 64) +
		`","Setup":"` + strings.Repeat("3", 64) + `","Versions":"` + strings.Repeat("4", 64) + `","Machine":"` + strings.Repeat("5", 64) +
		`","Environment":"` + strings.Repeat("6", 64) + `","Copied":"` + strings.Repeat("7", 64) + `"},"Passed":true,` +
		`"Tree":"` + strings.Repeat("a", 40) + `","Commit":"` + strings.Repeat("b", 40) + `","Base":"` + strings.Repeat("c", 64) +
		`","Started":"2026-12-30T11:00:00.000000005Z","Took":90000000000,"Womm":"0.1.0","Output":null}`

	if _, got, _ := bytes.Cut(read(t, path), []byte("\n")); string(got) != want {
		t.Errorf("the record is\n%s\nwant\n%s", got, want)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // The test made it.
	must(t, err)

	return text
}

// Each text has the right hash, so only what it says is wrong.
func TestRecordThatCannotBeUsed(t *testing.T) {
	t.Parallel()

	const damaged = "it is damaged"

	replace := func(before, after string) func(string) string {
		return func(text string) string { return strings.Replace(text, before, after, 1) }
	}

	tests := map[string]struct {
		change func(text string) string
		why    string
	}{
		"empty":              {func(string) string { return "" }, damaged},
		"null":               {func(string) string { return "null" }, "it is of version 0"},
		"no version":         {replace(`"Version":2,`, ""), "it is of version 0"},
		"older version":      {replace(`"Version":2`, `"Version":1`), "it is of version 1, and this womm uses version 2"},
		"newer version":      {replace(`"Version":2`, `"Version":3,"More":true`), "it is of version 3"},
		"cut short":          {func(text string) string { return text[:len(text)-1] }, damaged},
		"line after it":      {func(text string) string { return text + "\n" }, damaged},
		"record after it":    {func(text string) string { return text + text }, damaged},
		"space inside":       {replace(":", ": "), damaged},
		"unknown field":      {replace(`"Passed"`, `"More":1,"Passed"`), damaged},
		"unknown part":       {replace(`"Copied"`, `"More":1,"Copied"`), damaged},
		"field twice":        {replace(`"Passed":true`, `"Passed":false,"Passed":true`), damaged},
		"other capitals":     {replace(`"Passed"`, `"passed"`), damaged},
		"nothing on passing": {replace(`"Passed":true,`, ""), damaged},
		"text for passing":   {replace(`"Passed":true`, `"Passed":"true"`), damaged},
		"null for the time":  {replace(`"2026-12-30T11:00:00.000000005Z"`, "null"), damaged},
		"no such time":       {replace("2026-12-30", "2026-02-30"), damaged},
		"no time":            {replace("2026-12-30T11:00:00.000000005Z", "0001-01-01T00:00:00Z"), damaged},
		"less than no time":  {replace("90000000000", "-1"), damaged},
		"no womm":            {replace("0.1.0", ""), damaged},
		"short commit":       {replace(strings.Repeat("b", 40), strings.Repeat("b", 39)), damaged},
		"capitals in a tree": {replace(strings.Repeat("a", 40), strings.Repeat("A", 40)), damaged},
		"no commit":          {replace(strings.Repeat("b", 40), ""), damaged},
		"name of a base":     {replace(strings.Repeat("c", 64), "main"), damaged},
		"no name":            {replace(`"unit"`, `""`), damaged},
		"other inputs":       {replace(strings.Repeat("f", 64), strings.Repeat("e", 64)), "it belongs to another fingerprint"},
		"no record at all":   {func(string) string { return "[]" }, damaged},
	}

	for part, char := range map[string]string{
		"Fingerprint": "f", "Definition": "1", "Files": "2", "Setup": "3", "Versions": "4", "Machine": "5", "Environment": "6", "Copied": "7",
	} {
		field := `"` + part + `":"` + strings.Repeat(char, 64) + `"`

		for name, value := range map[string]string{"null": "null", "zeros": `"` + strings.Repeat("0", 64) + `"`, "empty": `""`, "short": `"` + strings.Repeat(char, 63) + `"`} {
			tests[part+" "+name] = struct {
				change func(text string) string
				why    string
			}{replace(field, `"`+part+`":`+value), damaged}
		}
	}

	store, path := saved(t)
	_, content, _ := bytes.Cut(read(t, path), []byte("\n"))

	for name, test := range tests {
		changed := test.change(string(content))
		if changed == string(content) {
			t.Fatalf("%s: nothing was changed", name)
		}

		must(t, os.WriteFile(path, seal([]byte(changed)), 0o600))
		store.assertNone(t, hash(t, "f"), "its saved result cannot be used: "+test.why)
	}

	must(t, os.WriteFile(path, append(seal(content), bytes.Repeat([]byte(" "), maxRecord)...), 0o600))
	store.assertNone(t, hash(t, "f"), "it is too large")

	must(t, os.WriteFile(path, content, 0o600))
	store.assertNone(t, hash(t, "f"), damaged)

	must(t, os.WriteFile(path, seal(content), 0o600))
	store.assertFound(t, hash(t, "f"))
}

// A record that was copied to the place of another one is not taken for it.
func TestRecordInTheWrongPlace(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	text := read(t, path)

	attempt := begin(t, store, hash(t, "e"))
	must(t, os.WriteFile(attempt.path+"/"+passName, text, 0o600))
	store.assertNone(t, hash(t, "e"), "it belongs to another fingerprint")
}

// damage changes a text as a disk or a killed program could.
func damage(random *rand.Rand, text []byte) []byte {
	from, to := random.IntN(len(text)), random.IntN(len(text)+1)
	if from > to {
		from, to = to, from
	}

	changed := bytes.Clone(text)

	switch random.IntN(7) {
	case 0:
		return changed[:from]
	case 1:
		return changed[from:]
	case 2:
		return append(changed[:from], text[to:]...)
	case 3:
		return append(changed[:to], text[from:]...)
	case 4:
		clear(changed[from:to])
	case 5:
		changed[from%len(changed)] = "0123456789abcdef\" ,:{}"[random.IntN(22)]
	default:
		changed[from%len(changed)] ^= 1 << random.IntN(8)
	}

	return changed
}

func TestDamagedRecordIsNeverAPass(t *testing.T) {
	t.Parallel()

	const attempts = 20000

	store := New(t.TempDir())
	attempt := begin(t, store, hash(t, "f"))
	path := filepath.Join(attempt.path, passName)

	saved, err := attempt.Save(reviewed(t, KeepOutput(cleaned(t, "what it printed\n"), false)))
	must(t, err)

	if !saved {
		t.Fatal("the result was not saved")
	}

	whole := read(t, path)
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // The same damage every time.
	changed, wellFormed := 0, 0

	for i := range attempts {
		text := damage(random, whole)
		for range random.IntN(3) {
			if len(text) > 0 {
				text = damage(random, text)
			}
		}

		if bytes.Equal(text, whole) {
			continue
		}

		changed++

		if _, content, _ := bytes.Cut(text, []byte("\n")); json.Valid(content) {
			wellFormed++
		}

		if record, err := decode(text, hash(t, "f")); record != nil || err == nil {
			t.Fatalf("this was accepted: %q", text)
		}

		// The disk is slow, and it makes no difference to most of them.
		if i%50 == 0 {
			must(t, os.WriteFile(path, text, 0o600))
			store.assertNone(t, hash(t, "f"), "cannot be used")
		}
	}

	t.Logf("of %d damaged records, %d were still JSON", changed, wellFormed)

	if changed < attempts/2 || wellFormed < attempts/50 {
		t.Error("too few of them show anything")
	}
}
