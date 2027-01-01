package clean

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// ofSize returns a file with the value and a comment that fills it up.
func ofSize(size int) []byte {
	line := "KEY=" + value + "\n#"

	return []byte(line + strings.Repeat("-", size-len(line)))
}

func TestLargeCopyFiles(t *testing.T) {
	t.Parallel()

	const most = 1 << 20

	for name, test := range map[string]struct {
		files      map[string][]byte
		unreadable []string
		hidden     bool
	}{
		"just fits":                 {map[string][]byte{"a": ofSize(most)}, nil, true},
		"one byte more":             {map[string][]byte{"a": ofSize(most + 1)}, []string{"a"}, false},
		"fit together":              {map[string][]byte{"a": []byte("#"), "b": ofSize(most - 1)}, nil, true},
		"one byte more together":    {map[string][]byte{"a": []byte("# "), "b": ofSize(most - 1)}, []string{"b"}, false},
		"the smallest come first":   {map[string][]byte{"a": make([]byte, 10*most), "b": make([]byte, most), "c": ofSize(100)}, []string{"a", "b"}, true},
		"alike, so by name":         {map[string][]byte{"c": []byte(strings.Repeat("#", most/2+1)), "b": ofSize(most/2 + 1)}, []string{"c"}, true},
		"what is unreadable counts": {map[string][]byte{"a": make([]byte, 100), "b": ofSize(most - 99)}, []string{"a", "b"}, false},
	} {
		cleaner, unreadable := New(Private{CopyFiles: test.files})
		if hidden := wants(cleaner)[value] == "KEY"; !slices.Equal(unreadable, test.unreadable) || hidden != test.hidden {
			t.Errorf("%s: unreadable are %q and the value is hidden: %t, want %q and %t", name, unreadable, hidden, test.unreadable, test.hidden)
		}
	}
}

func characters(cleaner *Cleaner) int {
	count := 0
	for _, secret := range cleaner.known().secrets {
		count += len(secret.want)
	}

	return count
}

func TestTooManyCharacters(t *testing.T) {
	t.Parallel()

	files := map[string][]byte{"a": []byte("KEY=" + value), "b": []byte("OTHER=" + other + "-longer")}
	variables := map[string]string{"VARIABLE": "Third-Value3"}

	cleaner, _ := New(Private{CopyFiles: files, Variables: variables})
	all := characters(cleaner)
	cleaner, _ = New(Private{Variables: variables})
	alone := characters(cleaner)

	for name, test := range map[string]struct {
		most       int
		unreadable []string
		err        error
	}{
		"just enough":                {all, nil, nil},
		"one too few":                {all - 1, []string{"b"}, nil},
		"only for the variable":      {alone, []string{"a", "b"}, nil},
		"too few for the variable":   {alone - 1, []string{"a", "b"}, ErrTooHard},
		"nothing at all may be kept": {-1, []string{"a", "b"}, ErrTooHard},
	} {
		cleaner, unreadable := newCleaner(Private{CopyFiles: files, Variables: variables}, test.most)
		if !slices.Equal(unreadable, test.unreadable) {
			t.Errorf("%s: unreadable are %q, want %q", name, unreadable, test.unreadable)
		}

		if got, err := cleaner.Clean("text"); !errors.Is(err, test.err) || (got.String() == "text") != (test.err == nil) {
			t.Errorf("%s: the output is %q and the error %v, want %v", name, got, err, test.err)
		}
	}

	// A comment can hold a value too.
	if _, unreadable := newCleaner(Private{CopyFiles: map[string][]byte{"a": []byte("# KEY=" + value)}}, 1); len(unreadable) != 1 {
		t.Error("a file with too much in a comment is not named")
	}
}

// The limit in use, with values that stand for 1.5 million characters and for 18 million.
func TestVeryLargeVariable(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": strings.Repeat("y", 300_000)}})
	if got, err := cleaner.Clean("text"); err != nil || got.String() != "text" {
		t.Errorf("with a variable that fits, the output is %q, %v", got, err)
	}

	cleaner, unreadable := New(Private{CopyFiles: map[string][]byte{"b": nil, "a": nil}, Variables: map[string]string{"KEY": strings.Repeat("~", 2<<20)}})
	if got, err := cleaner.Clean("text"); !errors.Is(err, ErrTooHard) || got.String() != "" || !slices.Equal(unreadable, []string{"a", "b"}) {
		t.Errorf("the output is %q, %v, and unreadable are %q", got, err, unreadable)
	}
}

// Each of these @ can end the password, so 1,000 bytes stand for 1.2 million characters.
func TestSmallFileWithVeryMuchInIt(t *testing.T) {
	t.Parallel()

	const most = 100_000

	content := "KEY=x://u:" + strings.Repeat("a@", 490)

	cleaner, unreadable := newCleaner(Private{CopyFiles: map[string][]byte{"a": []byte(content)}}, most)
	if len(unreadable) != 1 {
		t.Error("the file is not named")
	}

	// The last value may go over the limit.
	if count := characters(cleaner); count > most+6*len(content) {
		t.Errorf("%d characters are kept, want about %d at most", count, most)
	}
}

// Values that are met again are not kept, but to read them took 17 seconds for 1 MiB.
func TestReadingIsLimited(t *testing.T) {
	t.Parallel()

	// Each of the 490 @ can end the password, and each of the 10 # the value.
	line := "# A=x://u:" + strings.Repeat("a@", 490) + strings.Repeat("#b", 10) + "\n"

	_, unreadable := New(Private{CopyFiles: map[string][]byte{"a": []byte(strings.Repeat(line, 10)), "b": []byte(line)}})
	if !slices.Equal(unreadable, []string{"a"}) {
		t.Errorf("unreadable are %q, want only the file with many such lines", unreadable)
	}

	for name, test := range map[string]struct {
		content    string
		characters int
		read       int
	}{
		"a value":              {"KEY=" + value, mostCharacters, 72},
		"met again":            {strings.Repeat("KEY="+value+"\n", 3), mostCharacters, 216},
		"an address":           {"KEY=x://user:" + value + "@host", mostCharacters, 220},
		"many passwords":       {line, mostCharacters, 11_620_092},
		"far into the address": {"KEY=x://u:" + strings.Repeat("a@", 3000), mostCharacters, 1_034_036},
		"stopped early":        {line, 1000, 71_772},
	} {
		found := newSecrets(test.characters)
		found.addFile(test.content)

		if read := readsByCharacter*test.characters - found.unread; read != test.read {
			t.Errorf("%s: %d characters were read, want %d", name, read, test.read)
		}
	}
}

// This value takes the most room in base64, and is far longer than any real one.
func TestLongestValueFits(t *testing.T) {
	t.Parallel()

	found := newSecrets(mostCharacters)
	if !found.addFile("KEY="+strings.Repeat("~", 600_000)) || found.left < 0 || found.unread < 0 {
		t.Errorf("there is room for %d characters, and %d may still be read", found.left, found.unread)
	}
}

// In another order, a value with two names would count twice.
func TestOrderOfVariablesDoesNotMatter(t *testing.T) {
	t.Parallel()

	one, _ := New(Private{Variables: map[string]string{"A": value}})
	most := characters(one)

	for range 50 {
		cleaner, _ := newCleaner(Private{Variables: map[string]string{"B": value, "A": value, "C": value}}, most)
		if _, err := cleaner.Clean("text"); err != nil {
			t.Fatalf("with room for the value once, the error is %v", err)
		}
	}
}

func TestErrorSaysWhatToDo(t *testing.T) {
	t.Parallel()

	const advice = "`womm logs` shows it. If this happens again, unset the largest of these variables, or take large files out of `copy` in womm.yml"
	if !strings.HasSuffix(ErrTooHard.Error(), advice) {
		t.Errorf("the error is %q, want %q at its end", ErrTooHard, advice)
	}
}

// Most of the memory once went to values that were met again, and to lists that grew.
func TestNothingIsKeptTwice(t *testing.T) {
	t.Parallel()

	found := newSecrets(mostCharacters)

	for i := range 10 {
		found.addFile(fmt.Sprintf("KEY_%d=%s-%d\nAGAIN=%s-%d\n", i, value, i, value, i))
	}

	// The second name comes first in the alphabet, so each of the 10 values is there for
	// both, and each time as it is and in three places in base64.
	if kept := len(found.found); kept != 10*2*4 {
		t.Errorf("%d secrets are kept, want 80", kept)
	}

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": value, "OTHER": other}})
	for char, places := range cleaner.known().inside {
		if len(places) != cap(places) {
			t.Errorf("the list for %q has %d places and room for %d", char, len(places), cap(places))
		}
	}
}

// Files are read by their size, but the name is still the first in the alphabet.
func TestNameOfALargerFile(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a": []byte(value + "\n\n"), "b": []byte(value)}})
	requireWants(t, cleaner, "a", value)
}

// The alphabet for addresses has other characters for these two.
func TestBase64ForAddresses(t *testing.T) {
	t.Parallel()

	for secret, forms := range map[string][]string{"?????????": {"Pz8/Pz8/Pz8/", "Pz8_Pz8_Pz8_"}, "~~~~~~~~~": {"fn5+fn5+fn5+", "fn5-fn5-fn5-"}} {
		cleaner, _ := New(Private{Variables: map[string]string{"KEY": secret}})
		requireWants(t, cleaner, "KEY", forms...)
	}
}

// A value can also be the base64 text of another one. Then all of the base64 text
// around it is hidden.
func TestValueThatIsBase64OfAnother(t *testing.T) {
	t.Parallel()

	const encoded = "aHVudGVyMi1acTl4"

	for range 20 {
		cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a": []byte("KEY=" + encoded + " " + value)}})
		if got, err := cleaner.Clean("Basic YWJj" + encoded + "YWJj\n"); err != nil || got.String() != "Basic [KEY]\n" {
			t.Fatalf("the output is %q, %v", got, err)
		}
	}
}
