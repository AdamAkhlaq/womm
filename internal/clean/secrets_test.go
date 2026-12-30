package clean

import (
	"slices"
	"strings"
	"testing"
)

const (
	value = "hunter2-Zq9x"
	other = "other-Value7"
)

// wants returns what a cleaner looks for, with the name to show for it.
func wants(cleaner *Cleaner) map[string]string {
	names := map[string]string{}
	for _, secret := range cleaner.secrets {
		names[string(secret.want)] = secret.name
	}

	return names
}

func requireWants(t *testing.T, cleaner *Cleaner, name string, values ...string) {
	t.Helper()

	names := wants(cleaner)
	for _, value := range values {
		if names[value] != name {
			t.Errorf("%q is looked for as %q, want %q. All are %q", value, names[value], name, names)
		}
	}
}

func TestVariables(t *testing.T) {
	t.Parallel()

	const address = "https://admin%40home:p%40ss@word1@db.example.com/x?y=a@b"

	for name, test := range map[string]struct {
		value string
		want  []string
	}{
		"plain":                         {value, []string{value}},
		"an ordinary word":              {"production", []string{"production"}},
		"eight characters":              {"höntér22", []string{"höntér22"}},
		"seven characters":              {"höntér2", nil},
		"seven that are shown":          {"hunter2\r\u200b\x00", nil},
		"only blanks":                   {strings.Repeat(" \t\n", 9), nil},
		"characters that are not shown": {"hun\u200bter2-\x01Zq9x\r", []string{value}},
		"blanks around it":              {"  " + value + " ", []string{"  " + value + " ", value}},
		"several lines":                 {"first line\r\n  second line\nthird", []string{"first line\n  second line\nthird", "first line", "second line"}},
		"token in an address":           {"https://" + value + "@example.com", []string{value}},
		"user and password": {address, []string{
			address, "admin%40home", "admin@home", "p%40ss@word1", "p@ss@word1",
		}},
		"password that is not encoded": {"db://user:100%sure@@host", []string{"100%sure", "100%sure@"}},
		"not an address":               {"user:" + value + "@host", []string{"user:" + value + "@host"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cleaner, unreadable := New(Private{Variables: map[string]string{"KEY": test.value}})
			requireWants(t, cleaner, "KEY", test.want...)

			if len(unreadable) > 0 || test.want == nil && len(cleaner.secrets) > 0 {
				t.Errorf("unreadable files are %q and secrets %q, want none", unreadable, wants(cleaner))
			}
		})
	}
}

func TestCopyFiles(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		content string
		want    []string
	}{
		"plain":                            {"KEY=" + value, []string{value}},
		"between others":                   {"\n# note\n  \nA=1\r\nKEY=" + value + "\r\nB=2\r\n", []string{value}},
		"export":                           {"export KEY=" + value, []string{value}},
		"spaces":                           {"  KEY \t=  " + value + "  \n", []string{value}},
		"byte order mark":                  {"\ufeffKEY=" + value, []string{value}},
		"double quotes":                    {`KEY = "` + value + `"`, []string{value}},
		"single quotes":                    {`KEY='` + value + `' # note`, []string{value}},
		"other quote inside":               {`KEY="it's ` + value + `"`, []string{"it's " + value}},
		"equals sign":                      {"KEY=a=b==" + value, []string{"a=b==" + value}},
		"hash in quotes":                   {`KEY="abc#def ghi"`, []string{"abc#def ghi"}},
		"blanks in quotes":                 {`KEY=" ` + value + ` "`, []string{" " + value + " ", value}},
		"comment after":                    {"KEY=two words # note", []string{"two words"}},
		"hash inside":                      {"KEY=" + value + "#" + other, []string{value + "#" + other, value}},
		"words":                            {"KEY=" + value + " x", []string{value + " x", value}},
		"words with a tab":                 {"KEY=" + value + "\tx", []string{value + "\tx", value}},
		"hash inside, then a comment":      {"KEY=two words#x # note", []string{"two words#x"}},
		"equals sign in quotes":            {`KEY="abc=defgh"`, []string{"abc=defgh"}},
		"backslash before the other quote": {`KEY="ab\'cdefgh"`, []string{"ab'cdefgh"}},
		"commented out":                    {`#export KEY="` + value + ` x" # note`, []string{value + " x"}},
		"escapes":                          {`KEY="ab\"cd\\ef\$9h\ti\nj"`, []string{`ab\"cd\\ef\$9h\ti\nj`, "ab\"cd\\ef$9h\ti\nj"}},
		"quotes a shell removes":           {`KEY=ab"cd"'ef'\gh`, []string{`ab"cd"'ef'\gh`, "abcdefgh"}},
		"several lines in quotes":          {"KEY=\"-----BEGIN\nabcdefghijkl\nMNO==\n-----END\"\nB=2", []string{"-----BEGIN\nabcdefghijkl\nMNO==\n-----END", "abcdefghijkl"}},
		"after several lines":              {"A='1\n2' # note\nKEY=" + value, []string{value}},
		"dollar in single quotes":          {`KEY='$2b$10$abcdefgh'`, []string{"$2b$10$abcdefgh"}},
		"dollar before digits":             {"KEY=pa$$1234word", []string{"pa$$1234word"}},
		"empty value":                      {"EMPTY=\nempty=\nKEY=" + value, []string{value}},
		"mixed case with a value":          {"someKey=1\nKEY=" + value, []string{value}},
		"password of an address":           {`KEY="db://me:` + value + `@host"`, []string{value}},
		"names with other letters":         {"my.long-name_2=1\nKEY=" + value, []string{value}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cleaner, unreadable := New(Private{CopyFiles: map[string][]byte{".env": []byte(test.content)}})
			requireWants(t, cleaner, "KEY", test.want...)

			if len(unreadable) > 0 {
				t.Errorf("the file counts as unreadable")
			}
		})
	}
}

func TestUnreadableCopyFiles(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"a bare token":            value + "\n",
		"a name alone":            "KEY\nA=" + value,
		"a name with a blank":     "MY KEY=" + value,
		"JSON":                    "{\n  \"key\": \"" + value + "\",\n}",
		"YAML":                    "key: " + value,
		"base64":                  "aHVudGVyMi1acTl4eHh4eA==",
		"base64 with one":         "aHVudGVyMi1acTl4eHh4eHg=\n",
		"npm":                     "//registry.npmjs.org/:_authToken=" + value,
		"section":                 "[default]\nkey = " + value,
		"quote not closed":        "KEY=\"" + value + "\nB=2",
		"quote never closed":      "KEY='" + value + `\`,
		"quote closed too late":   "KEY=\"a\nB=" + value + "\"",
		"text after the quote":    `KEY="a"` + value,
		"word after the quote":    `KEY="a" ` + value,
		"hash after the quote":    `KEY="a"#` + value,
		"escaped single quote":    `KEY='a\' ` + value + `'`,
		"backslash at the end":    "KEY=" + value + "\\\nB=2",
		"variable":                "KEY=" + value + "$OTHER",
		"variable in braces":      "KEY='" + value + "${OTHER}'",
		"variable in quotes":      `KEY="` + value + `$OTHER"`,
		"command":                 "KEY=" + value + "$(id)",
		"command in back quotes":  "KEY=" + value + "`id`",
		"control character":       "KEY=" + value + "\x00",
		"direction character":     "KEY=" + value + "\u202e",
		"lone carriage return":    "A=1\rKEY=" + value,
		"not valid UTF-8":         "KEY=" + value + "\xff",
		"two bytes per character": "\xff\xfeK\x00E\x00Y\x00=\x001\x00",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, unreadable := New(Private{CopyFiles: map[string][]byte{"b": []byte(content), "a": []byte(content), "c": nil, "d": []byte("A=1")}})
			if !slices.Equal(unreadable, []string{"a", "b"}) {
				t.Errorf("unreadable files are %q, want a and b", unreadable)
			}
		})
	}
}

// Nothing is promised for such a file, but what is easy to find is looked for.
func TestLinesOfUnreadableFiles(t *testing.T) {
	t.Parallel()

	for _, content := range []string{
		value, "\ufeff" + value, "[a]\nkey = '" + value + "'", "{\n  \"key\": \"" + value + "\",\n}", "key: " + value + "\r\n", "a\xff\n" + value,
	} {
		cleaner, _ := New(Private{CopyFiles: map[string][]byte{"token.txt": []byte(content)}})
		requireWants(t, cleaner, "token.txt", value)
	}

	large := strings.Repeat("no value\n", longestUnreadable/9+1)
	if cleaner, unreadable := New(Private{CopyFiles: map[string][]byte{"a": []byte(large)}}); len(cleaner.secrets) > 0 || len(unreadable) != 1 {
		t.Errorf("the secrets of a large file are %q, want none", wants(cleaner))
	}
}

// Whichever order Go gives the names in, the same one is kept.
func TestNameOfASharedValue(t *testing.T) {
	t.Parallel()

	files := map[string][]byte{".env": []byte("D=" + value), "C": []byte(value), "A": []byte(value)}
	variables := map[string]string{"F": value, "E": value, "G": value}

	for range 50 {
		for name, private := range map[string]Private{
			"D": {CopyFiles: files, Variables: variables},
			"E": {Variables: variables},
			"A": {CopyFiles: map[string][]byte{"C": files["C"], "A": files["A"]}},
		} {
			cleaner, _ := New(private)
			requireWants(t, cleaner, name, value)

			if len(cleaner.secrets) != 1 {
				t.Fatalf("there are %d secrets, want 1", len(cleaner.secrets))
			}
		}
	}
}

// One long line may hold an address and many more of the sign that ends a user.
func TestLongAddress(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 2*longestAddress)
	cleaner, _ := New(Private{Variables: map[string]string{"A": "db://" + long + "@" + strings.Repeat("host@", longestAddress)}})
	requireWants(t, cleaner, "A", long)

	if len(cleaner.secrets) != 2 {
		t.Errorf("there are %d secrets, want 2", len(cleaner.secrets))
	}
}
