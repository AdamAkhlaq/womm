package passes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/clean"
)

func cleaned(t *testing.T, text string) clean.Output {
	t.Helper()

	output, err := knows("").Clean(text)
	must(t, err)

	return output
}

// knows returns a cleaner that knows one secret.
func knows(secret string) *clean.Cleaner {
	cleaner, _ := clean.New(clean.Private{Variables: map[string]string{"KEY": secret}})

	return cleaner
}

// reviewed returns the result of an advisory check.
func reviewed(t *testing.T, output *Output) *Record {
	t.Helper()

	record := result(t, hash(t, "f"))
	record.Output = output

	return record
}

func (o *Output) assert(t *testing.T, name, text string, cut bool, leftOut Reason) {
	t.Helper()

	got, err := o.Clean(knows(""))
	if got.String() != text || (err != nil) != (leftOut != "") || o.Cut() != cut || o.LeftOut() != leftOut {
		t.Errorf("%s: the output is %.100q (%v), cut: %t, left out: %q, want %.100q, %t and %q", name, got, err, o.Cut(), o.LeftOut(), text, cut, leftOut)
	}

	if err != nil && !strings.Contains(err.Error(), string(leftOut)) {
		t.Errorf("%s: the message does not give the reason: %v", name, err)
	}
}

// keep saves an output and finds it again, as another womm would.
func keep(t *testing.T, name string, output *Output) *Output {
	t.Helper()

	folder := t.TempDir()

	if saved, err := begin(t, New(folder), hash(t, "f")).Save(reviewed(t, output)); !saved || err != nil {
		t.Fatalf("%s: Save = %t, %v", name, saved, err)
	}

	found, why, err := New(folder).Find(hash(t, "f"), now, day)
	if err != nil || found == nil || found.Output == nil {
		t.Fatalf("%s: Find = %+v, %q, %v, want its output", name, found, why, err)
	}

	return found.Output
}

func TestOutputIsKept(t *testing.T) {
	t.Parallel()

	line := strings.Repeat("x", 99) + "\n"

	for name, test := range map[string]struct {
		printed string
		earlier bool
		text    string
		cut     bool
	}{
		"nothing":            {"", false, "", false},
		"nothing at the end": {"", true, "", true},
		"an empty line":      {"\n", false, "\n", false},
		"some lines":         {"<one> & \"two\"\n\n\tthree é 世 🙂\n", false, "<one> & \"two\"\n\n\tthree é 世 🙂\n", false},
		"no line break":      {"one\ntwo", false, "one\ntwo\n", false},
		"the end of it":      {"one\n", true, "one\n", true},
		"200 lines":          {strings.Repeat("a\n", 200), false, strings.Repeat("a\n", 200), false},
		"201 lines":          {"first\n" + strings.Repeat("a\n", 200), false, strings.Repeat("a\n", 200), true},
		"201 empty lines":    {strings.Repeat("\n", 201), false, strings.Repeat("\n", 200), true},
		"60,000 characters":  {"y" + strings.Repeat("世", 59_999), false, "y" + strings.Repeat("世", 59_999) + "\n", false},
		"60,001 characters":  {"y" + strings.Repeat("世", 60_000), false, strings.Repeat("世", 60_000) + "\n", true},
		"all its lines":      {strings.Repeat(line, 600), false, strings.Repeat(line, 200), true},
		// JSON has six characters for each.
		"the largest": {strings.Repeat("<", 60_000), false, strings.Repeat("<", 60_000) + "\n", false},
		"wide lines":  {strings.Repeat(strings.Repeat("🙂", 999)+"\n", 61), false, strings.Repeat(strings.Repeat("🙂", 999)+"\n", 60), true},
	} {
		made := KeepOutput(cleaned(t, test.printed), test.earlier)
		made.assert(t, name, test.text, test.cut, "")
		keep(t, name, made).assert(t, name+", read", test.text, test.cut, "")
	}

	for _, why := range []Reason{UnknownSecrets, TooHard, NoLog, LongLine} {
		made := LeaveOut(why)
		made.assert(t, string(why), "", false, why)
		keep(t, string(why), made).assert(t, string(why)+", read", "", false, why)
	}
}

// What the reader knows and the writer did not is found too.
func TestOutputIsCleanedAgain(t *testing.T) {
	t.Parallel()

	first, err := knows("the-first-secret").Clean("the-first-secret the-second-secret\n")
	must(t, err)

	output := keep(t, "two secrets", KeepOutput(first, false))

	if got, err := output.Clean(knows("the-second-secret")); err != nil || got.String() != "[KEY] [KEY]\n" {
		t.Errorf("the output is %q, %v", got, err)
	}

	hard := keep(t, "hard to search", KeepOutput(cleaned(t, strings.Repeat("-", 50_000)), false))

	if got, err := hard.Clean(knows(strings.Repeat("-", 300) + "x")); !errors.Is(err, clean.ErrTooHard) || got.String() != "" {
		t.Errorf("the output has %d bytes, %v, want that it is too hard to search", len(got.String()), err)
	}
}

// A record may have 1 MiB, to the byte. None that womm makes is as large.
func TestLargestRecord(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	record := result(t, hash(t, "f"))
	record.Name = strings.Repeat("n", 1<<20-len(read(t, path))+len("unit"))

	text, err := record.encode(hash(t, "f"))
	if err != nil || len(text) != 1<<20 {
		t.Fatalf("a record has %d bytes, %v, want 1 MiB", len(text), err)
	}

	must(t, os.WriteFile(path, text, 0o600))
	store.assertFound(t, hash(t, "f"))

	record.Name += "n"
	if _, err = record.encode(hash(t, "f")); err == nil || !strings.Contains(err.Error(), "it is too large") {
		t.Errorf("one byte more: %.300v, want that it is too large", err)
	}

	must(t, os.WriteFile(path, append(text, 'n'), 0o600))
	store.assertNone(t, hash(t, "f"), "it is too large")
}

// These texts are those of formatVersion 2.
func TestTextOfAnOutput(t *testing.T) {
	t.Parallel()

	for want, output := range map[string]*Output{
		`{"Text":"one\n","Cut":true,"LeftOut":""}`:               KeepOutput(cleaned(t, "one\n"), true),
		`{"Text":"","Cut":false,"LeftOut":"unknown secrets"}`:    LeaveOut(UnknownSecrets),
		`{"Text":"","Cut":false,"LeftOut":"too hard to search"}`: LeaveOut(TooHard),
		`{"Text":"","Cut":false,"LeftOut":"log not read"}`:       LeaveOut(NoLog),
		`{"Text":"","Cut":false,"LeftOut":"last line too long"}`: LeaveOut(LongLine),
		`{"Text":"\u003ca\u003e\n","Cut":false,"LeftOut":""}`:    KeepOutput(cleaned(t, "<a>\n"), false),
	} {
		text, err := reviewed(t, output).encode(hash(t, "f"))
		must(t, err)

		if _, got, _ := strings.Cut(string(text), `"Womm":"0.1.0",`); got != `"Output":`+want+"}" {
			t.Errorf("the record ends in %s, want the output %s", got, want)
		}
	}
}

// Each text has the right hash. None of them counts as a pass or as a failure.
func TestOutputThatCannotBeUsed(t *testing.T) {
	t.Parallel()

	store, path := saved(t)
	kept := `{"Text":"one\n","Cut":false,"LeftOut":""}`
	_, whole, _ := strings.Cut(string(read(t, path)), "\n")

	for _, passed := range []string{"true", "false"} {
		content := strings.Replace(whole, `"Passed":true`, `"Passed":`+passed, 1)
		put := func(output string) {
			must(t, os.WriteFile(path, seal([]byte(strings.Replace(content, `"Output":null`, `"Output":`+output, 1))), 0o600))
		}

		for _, output := range []string{
			`{"Text":"one\n","Cut":false,"LeftOut":"log not read"}`,
			`{"Text":"\n","Cut":false,"LeftOut":"unknown secrets"}`,
			`{"Text":"","Cut":true,"LeftOut":"too hard to search"}`,
			`{"Text":"","Cut":false,"LeftOut":"other"}`,
			`{"Text":"","Cut":false,"LeftOut":"Log not read"}`,
			`{"Text":"` + strings.Repeat(`\n`, 201) + `","Cut":false,"LeftOut":""}`,
			`{"Text":"` + strings.Repeat(`a\n`, 200) + `a","Cut":true,"LeftOut":""}`,
			`{"Text":"` + strings.Repeat("a", 60_001) + `","Cut":false,"LeftOut":""}`,
			`{"Text":"` + strings.Repeat("世", 60_001) + `\n","Cut":true,"LeftOut":""}`,
			`{"Text":"one\n","Cut":false}`, `{"Text":"one\n","LeftOut":""}`, `{"Cut":false,"LeftOut":""}`, `{}`, `[]`, `""`, `"one\n"`, `1`,
			`{"Text":null,"Cut":false,"LeftOut":""}`, `{"Text":"one\n","Cut":null,"LeftOut":""}`, `{"Text":1,"Cut":false,"LeftOut":""}`,
			`{"Text":"one\n","Cut":false,"LeftOut":"","More":1}`, `{"Text":"two\n","Text":"one\n","Cut":false,"LeftOut":""}`,
			`{"text":"one\n","Cut":false,"LeftOut":""}`, `{"Text":"one\n" ,"Cut":false,"LeftOut":""}`, `{"Text":"<\n","Cut":false,"LeftOut":""}`,
			"{\"Text\":\"\xff\",\"Cut\":false,\"LeftOut\":\"\"}",
			kept + `,"Output":null`, `null,"Output":` + kept, kept + `,"Passed":true`,
		} {
			put(output)
			store.assertNone(t, hash(t, "f"), "its saved result cannot be used: it is damaged")
		}

		put(kept)

		if passed == "true" {
			store.assertFound(t, hash(t, "f"))
		} else {
			store.assertNone(t, hash(t, "f"), "it did not pass the last time")
		}

		// As womm wrote them before they had an output.
		must(t, os.WriteFile(path, seal([]byte(strings.NewReplacer(`"Version":2`, `"Version":1`, `,"Output":null`, "").Replace(content))), 0o600))
		store.assertNone(t, hash(t, "f"), "its saved result cannot be used: it is of version 1, and this womm uses version 2")
	}
}

// KeepOutput and LeaveOut make none of these.
func TestOutputThatCannotBeSaved(t *testing.T) {
	t.Parallel()

	of := func(text string) func() string { return func() string { return text } }

	for name, output := range map[string]*Output{
		"too many lines":      {text: of(strings.Repeat("a\n", 201))},
		"too many characters": {text: of(strings.Repeat("a", 60_001) + "\n")},
		"a reason beside it":  {text: of("one\n"), leftOut: NoLog},
		"cut and left out":    {text: of(""), cut: true, leftOut: NoLog},
		"another reason":      LeaveOut("other"),
	} {
		store := New(t.TempDir())
		attempt := begin(t, store, hash(t, "f"))

		if saved, err := attempt.Save(reviewed(t, output)); saved || err == nil || !strings.Contains(err.Error(), "report it") {
			t.Errorf("%s: Save = %t, %v, want a fault in womm", name, saved, err)
		}

		if entries, err := os.ReadDir(attempt.path); err != nil || len(entries) > 0 {
			t.Errorf("%s: %v is left (%v), want nothing", name, entries, err)
		}
	}
}

// Of two runs that go on at once, the later one's output is kept.
func TestTwoRunsWithAnOutput(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	early, late := begin(t, New(folder), hash(t, "f")), begin(t, New(folder), hash(t, "f"))
	save := func(attempt *Attempt, text string) bool {
		saved, err := attempt.Save(reviewed(t, KeepOutput(cleaned(t, text), false)))
		must(t, err)

		return saved
	}

	if !save(late, "late\n") || save(early, "early\n") {
		t.Error("the later run did not save, or the earlier one did")
	}

	found, why, err := New(folder).Find(hash(t, "f"), now, day)
	if err != nil || found == nil {
		t.Fatalf("Find = %v, %q, %v", found, why, err)
	}

	found.Output.assert(t, "the later run", "late\n", false, "")
}

func TestOutputIsNotPrinted(t *testing.T) {
	t.Parallel()

	const printed = "what-the-check-printed"

	made := reviewed(t, KeepOutput(cleaned(t, printed), false))
	text, err := made.encode(hash(t, "f"))
	must(t, err)

	found, err := decode(text, hash(t, "f"))
	must(t, err)

	if !bytes.Contains(text, []byte(printed)) {
		t.Fatal("the output is not in the file")
	}

	for name, record := range map[string]*Record{"made": made, "read": found} {
		for _, holder := range []any{record, *record, record.Output, *record.Output, []any{record, *record.Output}, struct{ hidden Output }{*record.Output}} {
			shown := []string{errors.Join(errors.New(fmt.Sprint(holder))).Error()}
			for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
				shown = append(shown, fmt.Sprintf(format, holder))
			}

			encoded, err := json.Marshal(holder)
			shown = append(shown, string(encoded), fmt.Sprint(err))

			for _, text := range shown {
				if strings.Contains(text, printed) || strings.Contains(strings.ToLower(text), fmt.Sprintf("%x", printed)) {
					t.Errorf("%s: %T shows the output: %s", name, holder, text)
				}
			}
		}
	}
}
