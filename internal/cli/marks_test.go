package cli

import (
	"testing"
	"unicode/utf8"
)

func TestNeedsWords(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		environ []string
		want    bool
	}{
		"nothing":                 {nil, true},
		"UTF-8":                   {[]string{"LANG=en_GB.UTF-8"}, false},
		"as Linux also writes it": {[]string{"LANG=en_GB.utf8"}, false},
		"as macOS sets it":        {[]string{"LC_CTYPE=UTF-8"}, false},
		"with a modifier":         {[]string{"LANG=ca_ES.UTF-8@valencia"}, false},
		"another set":             {[]string{"LANG=en_GB.ISO-8859-1"}, true},
		"no set":                  {[]string{"LANG=en_GB"}, true},
		"C":                       {[]string{"LC_ALL=C"}, true},
		"LC_ALL wins":             {[]string{"LANG=C.UTF-8", "LC_CTYPE=C.UTF-8", "LC_ALL=C"}, true},
		"LC_CTYPE before LANG":    {[]string{"LANG=C", "LC_CTYPE=C.UTF-8"}, false},
		"empty is not set":        {[]string{"LC_ALL=", "LC_CTYPE=", "LANG=C.UTF-8"}, false},
		"another part":            {[]string{"LC_TIME=C.UTF-8"}, true},
		"the console of Linux":    {[]string{"LANG=C.UTF-8", "TERM=linux"}, true},
		"dumb":                    {[]string{"LANG=C.UTF-8", "TERM=dumb"}, false},
		"NO_COLOR":                {[]string{"LANG=C.UTF-8", "NO_COLOR=1"}, false},
		"the last counts":         {[]string{"LANG=C", "LANG=C.UTF-8"}, false},
	} {
		if got := needsWords(test.environ); got != test.want {
			t.Errorf("%s: needsWords = %t, want %t", name, got, test.want)
		}
	}
}

func TestMarks(t *testing.T) {
	t.Parallel()

	for kind, want := range map[mark][2]string{
		markPassed: {"✓", "ok  "}, markFailed: {"✗", "FAIL"}, markNote: {"~", "note"}, markNone: {"-", "-   "},
	} {
		if got := [2]string{kind.text(false), kind.text(true)}; got != want {
			t.Errorf("mark %d is %q, want %q", kind, got, want)
		}

		if utf8.RuneCountInString(want[0]) != 1 || len(want[1]) != 4 {
			t.Errorf("the lines after %q would not line up", want)
		}
	}
}
