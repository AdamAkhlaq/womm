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
	for _, secret := range cleaner.known().secrets {
		names[string(secret.want)] = secret.name
	}

	return names
}

// plain returns the secrets that are not in base64.
func plain(cleaner *Cleaner) []secret {
	return slices.DeleteFunc(slices.Clone(cleaner.known().secrets), func(one secret) bool { return one.encoded })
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
		"line with a semicolon":         {"x\n  ab;cdefgh\ny", []string{"ab;cdefgh"}},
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

			if len(unreadable) > 0 || test.want == nil && len(cleaner.known().secrets) > 0 {
				t.Errorf("unreadable files are %q and secrets %q, want none", unreadable, wants(cleaner))
			}
		})
	}
}

func TestCopyFiles(t *testing.T) {
	t.Parallel()

	const key = `-----BEGIN KEY-----\nabcdefghijkl\n-----END KEY-----\n`

	for name, test := range map[string]struct {
		content string
		want    []string
	}{
		"plain":                             {"KEY=" + value, []string{value}},
		"between others":                    {"\n# note\n  \nA=1\r\nKEY=" + value + "\r\nB=2\r\n", []string{value}},
		"export":                            {"export KEY=" + value, []string{value}},
		"spaces":                            {"  KEY \t=  " + value + "  \n", []string{value}},
		"byte order mark":                   {"\ufeffKEY=" + value + "\n# note", []string{value}},
		"double quotes":                     {`KEY = "` + value + `"`, []string{value}},
		"single quotes":                     {`KEY='` + value + "'\t# note", []string{value}},
		"other quote inside":                {`KEY="it's ` + value + `"`, []string{"it's " + value}},
		"double quotes inside":              {`KEY='{"a":"` + value + `"}'`, []string{`{"a":"` + value + `"}`}},
		"quotes in a comment":               {"KEY=" + value + "\t# it's \"x\" #1", []string{value}},
		"anything after the quote":          {`KEY="` + value + `" # it's $5`, []string{value}},
		"equals sign":                       {"KEY=a=b==" + value, []string{"a=b==" + value}},
		"equals sign in quotes":             {`KEY="abc=defgh"`, []string{"abc=defgh"}},
		"hash in quotes":                    {`KEY="abc#def ghi"`, []string{"abc#def ghi"}},
		"blanks in quotes":                  {`KEY=" ` + value + ` "`, []string{" " + value + " ", value}},
		"no-break space":                    {"KEY=abcdefg\u00a0", []string{"abcdefg\u00a0"}},
		"several lines in quotes":           {"KEY=\"-----BEGIN\nabcdefghijkl\nMNO==\n-----END\"\nB=2", []string{"-----BEGIN\nabcdefghijkl\nMNO==\n-----END", "abcdefghijkl"}},
		"after several lines":               {"A='1\n2' # note\nKEY=" + value, []string{value}},
		"empty value":                       {"EMPTY=\nempty=\nlast_1==\nKEY=" + value, []string{value}},
		"mixed case with a value":           {"someKey=1\nKEY=" + value, []string{value}},
		"password of an address":            {`KEY="db://me:` + value + `@host"`, []string{value}},
		"names with other letters":          {"my.long-name_2=1\nKEY=" + value, []string{value}},
		"connection string":                 {`KEY="Server=x; Password = ` + value + ` ;Mode=production;"`, []string{value, "production"}},
		"as many hashes as may be":          {"KEY=" + value + strings.Repeat("#a", mostHashes), []string{value}},
		"a ruler":                           {"KEY=" + value + " " + strings.Repeat("#", 99), []string{value}},
		"login without a scheme":            {"KEY=root:" + value + "@tcp(db:3306)/app", []string{value}},
		"password in a query":               {"KEY=db://host/app?user=me&password=hunter2%2DZq9x&x=1", []string{value, "hunter2%2DZq9x"}},
		"password first in a query":         {"KEY=db://me:a=b@host/app?password=" + value + "&x=1", []string{value}},
		"plus in a password":                {"KEY=db://me:abc+defgh%2D@host", []string{"abc+defgh-"}},
		"password among words":              {"KEY=\"host=db\tpassword=" + value + ` dbname=app"`, []string{value}},
		"second address":                    {"KEY=db://me:" + other + "@host,db://me:" + value + "@host", []string{value, other}},
		"scheme in a password":              {"KEY=db://me:abc://defgh@host", []string{"abc://defgh"}},
		"commented out":                     {`#export KEY="` + value + ` x" # note`, []string{value + " x"}},
		"commented out, unclear":            {"#\t# KEY=" + value + `\x`, []string{value + `\x`}},
		"dotenv keeps backslash n":          {`KEY='` + key + `'`, []string{key}},
		"dotenv decodes backslash n":        {`KEY="` + key + `"`, []string{"-----BEGIN KEY-----\nabcdefghijkl\n-----END KEY-----\n", "abcdefghijkl"}},
		"phpdotenv drops backslash":         {`KEY="abcd1\nefgh2"`, []string{"abcd1nefgh2"}},
		"Node ends at any hash":             {"KEY=" + value + "#" + other, []string{value + "#" + other, value}},
		"Ruby ends at blank and hash":       {"KEY=two words#x # note", []string{"two words#x"}},
		"godotenv ends at last hash":        {"KEY=pass #1word # note # x", []string{"pass #1word", "pass #1word # note"}},
		"Docker keeps the comment":          {"KEY=pass #1word", []string{"pass #1word"}},
		"shell ends at a blank":             {"KEY=" + value + "#a x", []string{value + "#a x", value + "#a"}},
		"shell ends at a tab":               {"KEY=" + value + "\tx", []string{value}},
		"shell writes to a file":            {"KEY=" + value + ">ab", []string{value}},
		"shell adds to a file":              {"KEY=" + value + ">>ab", []string{value}},
		"shell writes to a stream":          {"KEY=" + value + ">&2", []string{value}},
		"shell reads a file":                {"KEY=" + value + "<ab", []string{value}},
		"shell starts a pipe":               {"KEY=" + value + "|ab", []string{value}},
		"shell reads after an and":          {"KEY=https://h.example/?v=1&token=" + value, []string{value}},
		"shell reads the query":             {"KEY=postgres://u:p@h/d?sslmode=require&password=" + value, []string{value}},
		"shell reads brackets":              {"KEY=(" + value + ")", []string{value}},
		"part with line breaks":             {`KEY="a;b=1\nPassword=` + value + `"`, []string{value}},
		"django-environ, double quotes":     {`KEY='"` + value + `"'`, []string{value}},
		"Java takes lines apart":            {"KEY=\"a\nb: " + value + "\"", []string{value}},
		"braces that bash leaves":           {"KEY=" + value + "{ab}c # {d,e}", []string{value + "{ab}c"}},
		"no value and no blank":             {"A=\r\nB= # x\nKEY=\"" + value + "#x\"", []string{value + "#x"}},
		"shell ends at a semicolon":         {"KEY=" + value + "; export KEY", []string{value}},
		"shell reads what is after a blank": {"export KEY= 'B=" + value + "'", []string{value}},
		"no-break space, then hash":         {"KEY=\u00a0hunter2\t#x", []string{"\u00a0hunter2"}},
		"shell reads the next word":         {"export KEY=me PASSWORD=" + value, []string{value}},
		"shell reads after semicolon":       {"KEY=1;B=" + value, []string{value}},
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

	contents := map[string]string{
		"a bare token":                  value + "\n",
		"a name alone":                  "KEY\nA=" + value,
		"a name with a blank":           "MY KEY=" + value,
		"JSON":                          "{\n  \"key\": \"" + value + "\",\n}",
		"YAML":                          "key: " + value,
		"base64":                        "aHVudGVyMi1acTl4eHh4eA==",
		"base64 with one":               "aHVudGVyMi1acTl4eHh4eHg=\n",
		"base64, capital last":          "abcdefghijklmnO=",
		"base64, capital first":         "Abcdefghijklmno=",
		"npm":                           "//registry.npmjs.org/:_authToken=" + value,
		"section":                       "[default]\nkey = " + value,
		"Docker, two lines in quotes":   "KEY=\"a\n1x=long12345\n2x=longsecret2\"",
		"bash, words in braces":         "export KEY=hunter2{Zq9x,abcd}ef",
		"bash, range in braces":         "export KEY=hunter2{1..3}ef",
		"Node, blank for a value":       "KEY= \nB=\"hunter2-long#Zq9x\"",
		"Node, single quotes":           "KEY= \nB='hunter2-long#Zq9x'",
		"Node, tab for a value":         "KEY=\t\nB=\"hunter2-long#Zq9x\"",
		"Node, blank and Windows lines": "KEY= \r\nB=\"hunter2-long#Zq9x\"\r\n",
		"Node, blank and empty lines":   "KEY= \n\n\nB=\"hunter2-long#Zq9x\"",
		"Node, blank before export":     "KEY= \nexport B=\"hunter2-long#Zq9x\"",
		"quote not closed":              "KEY=\"" + value + "\nB=2",
		"quote never closed":            "KEY='" + value + `\`,
		"quote closed too late":         "KEY=\"a\nB=" + value + "\"",
		"text after the quote":          `KEY="a"` + value,
		"word after the quote":          `KEY="a" ` + value,
		"hash after the quote":          `KEY="a"#` + value,
		"quote inside":                  `KEY=it's-` + value,
		"quotes inside":                 `KEY=ab"` + value + `"`,
		"quote over two lines":          "KEY=ab'cd\nef=gh'",
		"command in back quotes":        "KEY=" + value + "`id`",
		"back quote in quotes":          "KEY='" + value + "`'",
		"accent, then a comment":        "KEY=" + value + "é # x",
		"accent, quote, comment":        `KEY="` + value + `é"	# x`,
		"many hashes":                   "KEY=" + strings.Repeat("a#", mostHashes+1),
		"control character":             "KEY=" + value + "\x00",
		"direction character":           "KEY=" + value + "\u202e",
		"line separator":                "KEY=" + value + "\u2028",
		"paragraph separator":           "KEY=" + value + "\u2029",
		"lone carriage return":          "A=1\rKEY=" + value,
		"not valid UTF-8":               "KEY=" + value + "\xff",
		"two bytes per character":       "\xff\xfeK\x00E\x00Y\x00=\x001\x00",
		"comment after the mark":        "\ufeff\n # KEY=" + value,
	}
	// What a dollar sign or a backslash does depends on the loader, on the quotes
	// and on what follows.
	for _, unclear := range []string{
		`$NAME`, `${NAME}`, `$(id)`, `$1`, `$$`, `$!`, `$?`, `$#`, `$`,
		`\\`, `\"`, `\'`, `\t`, `\r`, `\b`, `\u0041`, `\x41`, `\101`, `\$`, `\ `, `\\n`, `\`, "\\\n",
	} {
		contents["without quotes "+unclear] = "KEY=" + value + unclear + "x"
		contents["in double quotes "+unclear] = `KEY="` + value + unclear + `x"`
		contents["in single quotes "+unclear] = `KEY='` + value + unclear + `x'`
	}

	contents["without quotes, line break"] = `KEY=` + value + `\nx`
	contents["bash, single quotes"] = `KEY=$'` + value + `'`
	contents["bash, double quotes"] = `KEY=$"` + value + `"`
	contents["in a comment"] = `KEY=` + value + ` # $5`

	for name, content := range contents {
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

	large := strings.Repeat(" ", 1<<20-len(value)) + value

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a": []byte(large)}})
	requireWants(t, cleaner, "a", value)

	large += "\n"
	if cleaner, unreadable := New(Private{CopyFiles: map[string][]byte{"a": []byte(large)}}); len(cleaner.known().secrets) > 0 || len(unreadable) != 1 {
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

			if count := len(plain(cleaner)); count != 1 {
				t.Fatalf("there are %d secrets, want 1", count)
			}
		}
	}
}

// What follows a colon is not a value of its own if there is only one line.
func TestTextWithAColon(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a": []byte(`KEY="note: ordinary"`)}})
	if len(plain(cleaner)) != 1 {
		t.Errorf("the secrets are %q, want only the whole value", wants(cleaner))
	}
}

// Without a scheme it may be an e-mail address or any other text.
func TestLoginWithoutScheme(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": "administrator:a:longpass@tcp(db:3306)/app"}})
	requireWants(t, cleaner, "KEY", "a:longpass")

	if wants(cleaner)["administrator"] != "" {
		t.Error("the user counts as a secret")
	}
}

// A comment may be a very long ruler.
func TestLongComment(t *testing.T) {
	t.Parallel()

	cleaner, unreadable := New(Private{CopyFiles: map[string][]byte{"a": []byte("#A=" + strings.Repeat("value-#", 1000))}})
	if len(cleaner.known().secrets) > 2*4*mostHashes || len(unreadable) > 0 {
		t.Errorf("there are %d secrets and the unreadable files %q, want few and none", len(cleaner.known().secrets), unreadable)
	}
}

// One long line may hold an address and many more of the sign that ends a user.
func TestLongAddress(t *testing.T) {
	t.Parallel()

	short := strings.Repeat("y", longestAddress-2)
	cleaner, _ := New(Private{Variables: map[string]string{"A": "db://@" + short + "@@@"}})
	requireWants(t, cleaner, "A", "@"+short)

	// Each has three forms in base64 too.
	if len(cleaner.known().secrets) != 3*4 {
		t.Errorf("there are %d secrets, want 12", len(cleaner.known().secrets))
	}

	long := strings.Repeat("x", 2*longestAddress)
	cleaner, _ = New(Private{Variables: map[string]string{"A": "db://" + long + "@" + strings.Repeat("host@", longestAddress)}})
	requireWants(t, cleaner, "A", long)

	if count := len(plain(cleaner)); count != 2 {
		t.Errorf("there are %d secrets, want 2", count)
	}
}
