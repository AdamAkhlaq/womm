package clean

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math/rand/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func cleaned(t *testing.T, variables map[string]string, output string) string {
	t.Helper()

	cleaner, _ := New(Private{Variables: variables})

	text, err := cleaner.Clean(output)
	if err != nil {
		t.Fatal(err)
	}

	return text
}

func TestCleanRemovesSecrets(t *testing.T) {
	t.Parallel()

	// This is the spinner of pip.
	const spinner = "-\b \b\\\b \b|\b \b/\b \b"

	const lines = "first line 1\nsecond line\nthird"

	for name, test := range map[string]struct{ value, output, want string }{
		"alone":                                {value, value, "[KEY]"},
		"in a line":                            {value, "a " + value + " b\n", "a [KEY] b\n"},
		"twice in a row":                       {value, value + value, "[KEY][KEY]"},
		"an ordinary word":                     {"production", "in production mode", "in [KEY] mode"},
		"seven characters":                     {"hunter2", "hunter2", "hunter2"},
		"repeats itself":                       {"abababab", "xababababab", "x[KEY]"},
		"starts again inside":                  {value, "hunter2-" + value, "hunter2-[KEY]"},
		"colour inside":                        {value, "hun\x1b[1;31mter2\x1b[0m-Zq9x", "[KEY]"},
		"colour before":                        {value, "\x1b[31m" + value + "\x1b[m!", "[KEY]!"},
		"link inside":                          {value, "hunter2\x1b]8;;http://a\x07-Zq9x", "[KEY]"},
		"8-bit colour inside":                  {value, "hunter2\u009b31m-Zq9x", "[KEY]"},
		"lone escape before":                   {value, "\x1b" + value, "[KEY]"},
		"colour broken off":                    {value, "\x1b[1;2" + value, "[KEY]"},
		"title broken off":                     {value, "\x1b]0;" + value + "\n", "[KEY]\n"},
		"broken off, then colour":              {value, "\x1b[1;2hun\x1b[1mter2\x1b[-Zq9x", "[KEY]"},
		"broken off inside":                    {"abcd1234;5mxyz", "abcd\x1b[31234;5mxyz", "[KEY]"},
		"sequence is in the value":             {"abc[31mdefg", "abc\x1b[31mdefg", "[KEY]"},
		"control characters inside":            {value, "h\x00u\rnt\x7fer2\u200b-\u202eZq9x", "[KEY]"},
		"invisible in the value":               {"hun\u200bter2-\x01Zq9x", value, "[KEY]"},
		"wrapped":                              {value, "  hunter2\r\n \t-Zq9x", "  [KEY]"},
		"wrapped, not indented":                {"hunter2 -Zq9x", "hunter2\n -Zq9x", "[KEY]"},
		"written over inside":                  {value, "hunter2\nxxx\r-Zq9x", "[KEY]"},
		"indent with a colour":                 {value, "hunter2\n \x1b[31m\x1b[K  -Zq9x", "[KEY]"},
		"broken off, then coloured indent":     {value, "\x1b[hunter2\n\x1b[31m  -Zq9x", "[KEY]"},
		"written over from its start":          {value, "h\runter2\n\x1b[31m  -Zq9x", "[KEY]"},
		"broken off, then a line written over": {value, "\x1b[hunter2\nxxx\r-Zq9x", "[KEY]"},
		"written over twice":                   {value, "hun\rter2\nxx\r-Zq9x", "[KEY]"},
		"several states of a line":             {value, "\x1b[hunter2\n1%\r-Zq\r9x\r!", "!"},
		"first state of a line":                {value, "\x1b[hunter2\n1%\r-Zq9x\r2%", "2%"},
		"broken off after an indent":           {value, "hunter2\n  \x1b[1;2-Zq9x", "[KEY]"},
		"title broken off before an end":       {value, "hunter2\n\x1b]0;-Zq9x\n", "[KEY]\n"},
		"wrapped at a blank":                   {"correct horse battery", "a correct\nhorse \r\n  battery", "a [KEY]"},
		"wrapped at several blanks":            {"correct  \thorse", "correct\nhorse", "[KEY]"},
		"wrapped, blanks in between":           {"correct  horse", "correct\n horse", "[KEY]"},
		"short lines, indented":                {"ab: 1\ncd: 2\nef: 3", "  ab: 1\n  cd: 2\n  ef: 3", "  [KEY]"},
		"moved over a blank":                   {"correct horse", "correct\x1b[1Chorse", "[KEY]"},
		"blank at the end":                     {"hunter2 ", "hunter2\nx", "hunter2\nx"},
		"typed wrong":                          {value, "hunter2x\b-Zq9x", "[KEY]"},
		"typed wrong and erased":               {value, "hunter2x\b \b-Zq9x", "[KEY]"},
		"blank at the end of a line":           {value, "hunter2 \n-Zq9x", "[KEY]"},
		"padded on both sides":                 {"hunter2-Zq9xAbCdEf0123456789xyz", "  hunter2-Zq9xAbCdEf01  \n  23456789xyz           \n", "  [KEY]           \n"},
		"blanks before a Windows line break":   {value, "hunter2 \t\r\n  -Zq9x", "[KEY]"},
		"coloured blanks at the end":           {value, "hunter2\x1b[0m \x1b[44m \x1b[K\n-Zq9x", "[KEY]"},
		"blanks at the end of the output":      {value, "hunter2  ", "[KEY]"},
		"wrapped at a blank, then padded":      {"correct horse", "correct   \n horse", "[KEY]"},
		"blank, then an empty line":            {value, "hunter2 \n\n-Zq9x", "hunter2 \n\n-Zq9x"},
		"blank on its own line":                {"correct horse", "correct\nxx\r \x1b[0m\n  horse", "[KEY]"},
		"several blanks on their own line":     {"correct horse", "correct\n  \nhorse", "[KEY]"},
		"empty line in a value of two lines":   {"abcdefg\nhijk", "abcdefg\n\n hijk", "[KEY]"},
		"backspaces after a line break":        {value, "is \x1b[hunter2\n\b\b  -Zq9x", "is [KEY]"},
		"line of coloured blanks":              {value, "hunter2\n\x1b[44m  \x1b[0m\n-Zq9x", "hunter2\n  \n-Zq9x"},
		"spinner of one character":             {"----------", "a " + strings.Repeat("-\b \b", 50), "a [KEY]"},
		"spinner":                              {"----------", "a " + strings.Repeat(spinner, 40), "a " + strings.Repeat(`- \ | / `, 40)},
		"bold by typing twice":                 {value, "h\bhu\bun\bnt\bte\ber\br2\b2-\b-Z\bZq\bq9\b9x\bx!", "[KEY]!"},
		"empty line inside":                    {value, "hunter2\n \n-Zq9x", "hunter2\n \n-Zq9x"},
		"lines":                                {lines, "a " + lines + " b", "a [KEY] b"},
		"lines with other endings":             {strings.ReplaceAll(lines, "\n", "\r\n"), lines, "[KEY]"},
		"one line of several":                  {lines, "> second line\n> x", "> [KEY]\n> x"},
		"not valid UTF-8":                      {"hunter2\xff-Zq9", "hunter2\xff-Zq9 \xff", "[KEY] \ufffd"},
		"empty Windows line inside":            {value, "hunter2\r\n\r\n-Zq9x", "hunter2\n\n-Zq9x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanRemovesEncodedSecrets(t *testing.T) {
	t.Parallel()

	const (
		slashes = `C:\new\\folder`
		quotes  = `it's "9<tea>&'`
		lines   = "first line 1\nsecond line\nthird"
	)

	quoted := func(text string) string {
		data, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}

	for name, test := range map[string]struct{ value, output, want string }{
		"killed while printing":           {value, "it is hunter2\n\n", "it is [KEY]\n\n"},
		"half before dots":                {value, "hunter...", "[KEY]..."},
		"less than half before dots":      {value, "hunte...", "hunte..."},
		"base64 in two lines":             {value, base64.StdEncoding.EncodeToString([]byte(value + value))[:24] + "\n" + base64.StdEncoding.EncodeToString([]byte(value + value))[24:] + ".", "[KEY]."},
		"character by its number":         {"pass\U0001f600word1", strconv.QuoteToASCII("pass\U0001f600word1"), `"[KEY]"`},
		"ends inside a percent code":      {"hunter22éZq9x4567", "is hunter22%C", "is [KEY]%C"},
		"ends inside a JSON code":         {"hunter22éZq9x4567", `is hunter22\u00`, `is [KEY]\u00`},
		"dots inside an entity":           {"hunter22éZq9x4567", "is hunter22&eac...", "is [KEY]&eac..."},
		"half, then a percent sign":       {"hunter22éZq9x4567", "is hunter22%abcdefghijk", "is hunter22%abcdefghijk"},
		"dots in a title too":             {"abcdefgh-klm", "abcdefgh\x1b]0;...x\x07… is", "[KEY]… is"},
		"doubled double quotes":           {`say "hi" now`, `"say ""hi"" now"`, `"[KEY]"`},
		"another character in codes":      {"hunter2BZq9x", "hunter2%41%42Zq9x", "hunter2%41%42Zq9x"},
		"entity of two characters":        {"hunter2fZq9x", "hunter2&fjlig;Zq9x", "hunter2&fjlig;Zq9x"},
		"all of base64 for addresses":     {"???>>>???>>>", base64.URLEncoding.EncodeToString([]byte("???>>>???>>>")), "[KEY]"},
		"dots inside a number":            {"hunter22éZq9x4567", "is hunter22&#23...", "is [KEY]&#23..."},
		"starts inside a percent code":    {"hunter22éZq9x4567", "A9Zq9x4567 is", "A9[KEY] is"},
		"starts inside a JSON code":       {"hunter22éZq9x4567", "u00e9Zq9x4567 is", "u00e9[KEY] is"},
		"dots, then the end of an entity": {"hunter22éZq9x4567", "is ...cute;Zq9x4567", "is ...cute;[KEY]"},
		"half, then a colour ends":        {value, "is hunter2\n\x1b[0m", "is [KEY]"},
		"no base64 before it":             {value, "x#aHVudGVyMi1acTl4#", "x#[KEY]#"},
		"a word after a cut word":         {"webserver", "...the server", "...the server"},
		"colour inside a code":            {"hunter2/Zq9x4567", "hunter2%2\x1b[0mFZq9x4567 is", "[KEY] is"},
		"shell goes on in the next line":  {value, "hunter2\\\n  -Zq9x", "[KEY]"},
		"base64, wrapped and coloured":    {value, "aHVu\x1b[1mdGVy \n   Mi1acTl4", "[KEY]"},
		"base64, typed wrong":             {value, "aHVudGVyx\bMi1acTl4", "[KEY]"},
		"left out by dots":                {value, "got 'hunter2...'", "got '[KEY]...'"},
		"left out by an ellipsis":         {value, "got 'hunter2…er2-Zq9x'", "got '[KEY]…[KEY]'"},
		"only the end after dots":         {value, "...er2-Zq9x is", "...[KEY] is"},
		"broken off after dots":           {value, "...\x1b[1;2-Zq9x is", "...[KEY] is"},
		"colour after dots":               {value, "...\x1b[1mer2-Zq9x is", "...[KEY] is"},
		"many backslashes":                {value, `\\\\` + strings.Join(strings.Split(value, ""), `\\\\\`), `\\\\[KEY]`},
		"code after dots":                 {"ab\"cdefgh", `"...\"cdefgh"`, `"...\[KEY]"`},
		"text starts inside":              {value, "er2-Zq9x is", "[KEY] is"},
		"a word after dots":               {"webserver", "starting...\nserver up", "starting...\nserver up"},
		"dots in the value":               {"abcdefghi...jklmnop", "abcdefghi...jklmnop", "[KEY]"},
		"JSON":                            {quotes, quoted(quotes), `"[KEY]"`},
		"JSON in JSON":                    {quotes, quoted(quoted(quotes)), `"\"[KEY]\""`},
		"Go":                              {quotes, strconv.Quote(quotes), `"[KEY]"`},
		"ASCII only":                      {"pässwörd €", strconv.QuoteToASCII("pässwörd €"), `"[KEY]"`},
		"bytes":                           {"pässwörd €", `b'p\xc3\xa4ssw\303\266rd \xe2\x82\xac'`, "b'[KEY]'"},
		"backslashes in JSON":             {slashes, quoted(slashes), `"[KEY]"`},
		"backslashes as they are":         {slashes, slashes, "[KEY]"},
		"only backslashes":                {`\\\\\\\\\`, `a\b \\\\\\\\\`, `a\b [KEY]`},
		"shell":                           {quotes, `'it'\''s "9<tea>&'\'''`, "'[KEY]'"},
		"Python's shell":                  {quotes, `'it'"'"'s "9<tea>&'"'"''`, "'[KEY]'"},
		"shell with backslashes":          {quotes, `it\'s\ \"9\<tea\>\&\'`, "[KEY]"},
		"doubled quotes":                  {quotes, `'it''s "9<tea>&'''`, "'[KEY]'"},
		"HTML":                            {quotes, html.EscapeString(quotes), "[KEY]"},
		"HTML by name":                    {quotes, "it&apos;s &quot;9&lt;tea&gt;&amp;&#x27;", "[KEY]"},
		"query":                           {quotes, "?q=" + url.QueryEscape(quotes) + "&b", "?q=[KEY]&b"},
		"lower case codes":                {"a/b/c/d/e", "a%2fb%2fc%2fd%2fe", "[KEY]"},
		"first character as a code":       {"/a/b/c/d/e", "%2Fa/b/c/d/e", "[KEY]"},
		"base64":                          {value, "Basic " + base64.StdEncoding.EncodeToString([]byte(value)), "Basic [KEY]"},
		"base64, one before":              {value, base64.StdEncoding.EncodeToString([]byte("a" + value + "bc")), "[KEY]"},
		"base64, two before":              {value, base64.StdEncoding.EncodeToString([]byte("ab" + value)), "[KEY]"},
		"base64 for addresses":            {"??>>??>>", base64.URLEncoding.EncodeToString([]byte("??>>??>>")), "[KEY]"},
		"lines in JSON":                   {lines, quoted(lines), `"[KEY]"`},
		"lines with \\r\\n in JSON":       {lines, `"first line 1\r\nsecond line\r\nthird"`, `"[KEY]"`},
		"bytes as characters":             {"pässwörd", `p\xe4ssw\u00f6rd`, "[KEY]"},
		"base64 in base64 text":           {value, "x/y=" + base64.StdEncoding.EncodeToString([]byte(value+value)) + ".", "[KEY]."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanWithSeveralSecrets(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		variables    map[string]string
		output, want string
	}{
		"one in another":        {map[string]string{"A": "12345678", "B": "0123456789"}, "0123456789 12345678", "[B] [A]"},
		"one starts both":       {map[string]string{"A": "12345678", "B": "1234567890"}, "1234567890 12345678", "[B] [A]"},
		"overlap":               {map[string]string{"A": "abcdefgh", "B": "efghijklmn"}, "abcdefghijklmn!", "[B]!"},
		"overlap chain":         {map[string]string{"A": "abcdefghij", "B": "ijklmnop", "C": "opqrstuv"}, "abcdefghijklmnopqrstuv!", "[A]!"},
		"longest in the middle": {map[string]string{"A": "abcdefgh", "B": "ghijklmnop", "C": "opqrstuvw"}, "abcdefghijklmnopqrstuvw", "[B]"},
		"side by side":          {map[string]string{"A": "abcdefgh", "B": "ijklmnop"}, "abcdefghijklmnop", "[A][B]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, test.variables, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanLeavesOnlyText(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ output, want string }{
		"nothing":                   {"", ""},
		"colours":                   {"\x1b[1;31mred\x1b[0m\tand\n", "red\tand\n"},
		"colon colours":             {"\x1b[38:2::1:2:3mred", "red"},
		"character set":             {"\x1b(Bplain", "plain"},
		"saved place":               {"\x1b7text\x1b8", "text"},
		"title":                     {"\x1b]0;title\x07text", "text"},
		"title in 8 bits":           {"\u009d0;title\u009ctext", "text"},
		"link":                      {"\x1b]8;;https://a.b\x1b\\text\x1b]8;;\x1b\\", "text"},
		"other strings":             {"\x1bPa b\x1b\\1\x1bXa b\x1b\\2\x1b^a b\x1b\\3\x1b_a b\x1b\\4", "1234"},
		"first and last characters": {"\x1b[?1l1\x1b[ @2\x1b[/~3\x1b[@4\x1b 05\x1b/~6\x1b07", "1234567"},
		"message at the end":        {"a\n\x1b]0;b\nc", "a\n\nc"},
		"broken sequence":           {"\x1b[1;2\nnext", "\nnext"},
		"escape at the end":         {"text\x1b", "text"},
		"progress":                  {"start\n10%\r20%\rdone\nend", "start\ndone\nend"},
		"progress in colour":        {"10%\r\x1b[K\x1b[1mdone", "done"},
		"Windows lines":             {"a\r\nb\r\n", "a\nb\n"},
		"control characters":        {"a\x00b\bc\x7fd\u0085e", "abcde"},
		"direction":                 {"a\u202eb\u2066c\u200fd\u200be\ufefff\u2028g", "abcdefg"},
		"not valid UTF-8":           {"a\xffb\xc3", "a\ufffdb\ufffd"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, nil, test.output); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

// Half a secret at the end or the start of the output is half too much.
func TestNoHalfSecretIsLeft(t *testing.T) {
	t.Parallel()

	const long = "Xy7-Qw3_Er5.Ty9!Ui1"

	requireNoPart := func(output string) {
		for i := range len(long) - 5 {
			if part := long[i : i+6]; strings.Contains(output, part) {
				t.Fatalf("%q of the secret is in %q", part, output)
			}
		}
	}

	variables := map[string]string{"KEY": long}

	for size := 10; size <= len(long); size++ {
		requireNoPart(cleaned(t, variables, "a "+long[:size]))
		requireNoPart(cleaned(t, variables, long[len(long)-size:]+" a"))
	}
}

func TestNameOfAFileIsCleaned(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{CopyFiles: map[string][]byte{"a\x1b[1m\n\u202e\tb\u200b\u2028": []byte(value)}})
	if got, err := cleaner.Clean(value); got != "[a[1mb]" || err != nil {
		t.Errorf("cleaned output is %q, want [a[1mb], and the error %v", got, err)
	}
}

// manySecrets returns more secrets than a repository is likely to have.
func manySecrets() Private {
	random := rand.New(rand.NewPCG(20261230, 1)) //nolint:gosec // The test has to repeat itself.
	variables := map[string]string{"MODE": "production", "RULE": "----------", "SAME": strings.Repeat("p", 40)}

	for i := range 100 {
		var word strings.Builder
		for range 10 + random.IntN(50) {
			word.WriteByte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"[random.IntN(62)])
		}

		variables[fmt.Sprintf("KEY%d", i)] = word.String()
	}

	variables["PEM"] = strings.Join(slices.Sorted(maps.Values(variables)), "\n")

	return Private{Variables: variables}
}

// An ordinary log must stay far from the limit, or output would be left out for
// no reason.
func TestStepsOfAnOrdinaryLog(t *testing.T) {
	t.Parallel()

	private := manySecrets()
	private.Variables["PEM"] = "-----BEGIN PRIVATE KEY-----"
	private.Variables["RULE"] = "----------"
	cleaner, _ := New(private)

	for name, line := range map[string]string{
		"colours":                 "\x1b[32m✓\x1b[0m \x1b[2mcompiling the package in production... done\x1b[22m (12 ms)\n",
		"rules":                   strings.Repeat("-", 80) + "\r\n\r\n",
		"path":                    "    at Object.<anonymous> (/home/user/project/node_modules/parser/lib/index.js:10:5)\n",
		"spinner of pip":          strings.Repeat("-\b \b\\\b \b|\b \b/\b \b", 20),
		"coloured box":            "a map\n" + strings.Repeat("\x1b[44m"+strings.Repeat(" ", 60)+"\x1b[0m\n", 5),
		"coloured bar":            "a map " + strings.Repeat("\x1b[42m \x1b[43m ", 100) + "\x1b[0m\n",
		"coloured bar, then text": "a map " + strings.Repeat("\x1b[42m \x1b[43m ", 100) + "\x1b[0m 100%\n",
		"spinner":                 "\r\x1b[K\x1b[36m|\x1b[39m pulling",
		"YAML":                    "production:\n        password: production\n                - pod: p\n",
		"JSON":                    "        {\n            \"p\": \"password\",\n            \"path\": [\n                \"p\"\n",
	} {
		search := newSearch(text(strings.Repeat(line, 200)))
		search.regions(cleaner)

		if most := stepsByCharacter * len(search.text) / 2; search.steps > most {
			t.Errorf("%s: %d characters took %d steps, want at most %d", name, len(search.text), search.steps, most)
		}
	}
}

func TestStepsAreCounted(t *testing.T) {
	t.Parallel()

	// The forms in base64 would add a few steps.
	plainly := func(values map[string]string) *Cleaner {
		cleaner, _ := New(Private{Variables: values})
		for char, places := range cleaner.starting {
			cleaner.starting[char] = slices.DeleteFunc(places, func(at place) bool { return cleaner.secrets[at.secret].encoded })
		}

		return cleaner
	}

	cleaner := plainly(map[string]string{"KEY": value})
	blanks := strings.Repeat(" ", 100)

	// Each character is read once. From the h on, each comparison is a step, and to
	// skip something takes ten and one for each place where the secret may go on.
	for name, test := range map[string]struct {
		output string
		steps  int
	}{
		"plain":              {value, len(value) + len(value)},
		"many skips":         {"h" + strings.Repeat("\x00", 100), 101 + 1 + 100*(1+10+1) + 1},
		"a long skip":        {"h\x1b]" + strings.Repeat("a", 100), 103 + 1 + (1 + 10 + 102) + 102},
		"an indent":          {"h\n" + blanks + "x", 103 + 1 + 101 + (1 + 10 + 1) + 1},
		"blanks at the end":  {"h" + blanks + "\nxy", 104 + 1 + 100 + 2 + (1 + 10 + 1) + 1},
		"a line without end": {"h\n" + strings.Repeat("a", 100), 102 + 1 + 100 + (1 + 10 + 1) + 1},
	} {
		// At its start the output could go on with the rest of a secret.
		search := newSearch(text("\n" + test.output))
		search.regions(cleaner)

		if want := 1 + test.steps; search.steps != want {
			t.Errorf("%s: the search took %d steps, want %d", name, search.steps, want)
		}
	}

	// Two secrets come to the same line break. The indent after it is read once.
	two := plainly(map[string]string{"A": "hello-Zq9x", "B": value})
	search := newSearch(text("\nh\n" + blanks + "x"))
	search.regions(two)

	if want := 104 + 101 + 2*(1+(1+10+1)+1); search.steps != want {
		t.Errorf("two secrets took %d steps, want %d", search.steps, want)
	}

	// The two blanks may be gone where something is skipped.
	search = newSearch(text("\nh\x00~"))
	search.regions(plainly(map[string]string{"KEY": "h  unter2-Zq9x"}))

	if want := 4 + 1 + (1 + 3*(10+1)) + 3; search.steps != want {
		t.Errorf("a secret with blanks took %d steps, want %d", search.steps, want)
	}

	if most := newSearch(make(text, 1000)).most; most != 200_000 {
		t.Errorf("a text of 1,000 characters may take %d steps, want 200,000", most)
	}
}

func TestVeryLongTextIsNotCleaned(t *testing.T) {
	t.Parallel()

	const most = 1 << 20

	cleaner, _ := New(Private{})
	if got, err := cleaner.Clean(strings.Repeat("é", most)); err != nil || len(got) != 2*most {
		t.Errorf("the output has %d bytes, want %d, and the error is %v", len(got), 2*most, err)
	}

	if got, err := cleaner.Clean(strings.Repeat("a", most+1)); !errors.Is(err, ErrTooHard) || got != "" {
		t.Errorf("the error is %v and the output has %d bytes, want ErrTooHard and none", err, len(got))
	}
}

func TestPrintedCleanerHidesItsSecrets(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": value}})
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		for _, printed := range []any{cleaner, *cleaner} {
			if got := fmt.Sprintf(format, printed); got != "clean.Cleaner" {
				t.Errorf("%s prints %q", format, got)
			}
		}
	}
}

// Many ways lead to one place. What follows from there is tried only once.
func TestStepsAreNotRepeated(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": "ppppppppq"}})
	search := newSearch(text("\n" + strings.Repeat("p\x1b]p", 15)))
	search.regions(cleaner)

	if most := 50_000; search.steps > most {
		t.Errorf("the search took %d steps, want at most %d", search.steps, most)
	}
}

// Whatever the output is, the work is in proportion to its length.
func TestStepsHaveALimit(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(manySecrets())

	for name, test := range map[string]struct {
		output  string
		tooHard bool
	}{
		"titles that never end": {strings.Repeat("p\x1b]", 500), true},
		"colours between":       {strings.Repeat("p\x1b[1m", 500), true},
		"the same letter":       {strings.Repeat("p", 5_000), false},
		"characters not shown":  {strings.Repeat("p"+strings.Repeat("\x00", 500), 5), true},
		"one long title":        {"p\x1b]" + strings.Repeat("p", 2_000), true},
		"many not shown":        {"p" + strings.Repeat("\x00", 2_000), true},
		"indents":               {strings.Repeat("p\n"+strings.Repeat(" ", 20), 200), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			search := newSearch(text(test.output))
			search.regions(cleaner)

			// The last step may skip the whole text.
			if most := search.most + len(search.text) + 20; search.steps > most {
				t.Errorf("%d characters took %d steps, want at most %d", len(search.text), search.steps, most)
			}

			if search.gaveUp() != test.tooHard {
				t.Errorf("the search gave up after %d steps: %t, want %t", search.steps, search.gaveUp(), test.tooHard)
			}
		})
	}
}

func TestCleanGivesUp(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": strings.Repeat("-", 300) + "x"}})
	if got, err := cleaner.Clean(strings.Repeat("-", 2_000)); !errors.Is(err, ErrTooHard) || got != "" {
		t.Errorf("the error is %v and the output has %d bytes, want ErrTooHard and none", err, len(got))
	}
}

// forms encode a character at a time, apart from base64.
var forms = map[string]func(string) string{
	"plain": unchanged,
	"JSON": func(s string) string {
		data, _ := json.Marshal(s) //nolint:errchkjson // A string has no error.

		return strings.TrimSuffix(strings.TrimPrefix(string(data), `"`), `"`)
	},
	"Go": func(s string) string {
		return strings.TrimSuffix(strings.TrimPrefix(strconv.QuoteToASCII(s), `"`), `"`)
	},
	"query":  url.QueryEscape,
	"path":   url.PathEscape,
	"HTML":   html.EscapeString,
	"shell":  func(s string) string { return strings.ReplaceAll(s, "'", `'\''`) },
	"base64": func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) },
}

func unchanged(s string) string { return s }

// printer writes made-up output.
type printer struct {
	text   strings.Builder
	random *rand.Rand
	// ends holds where the program may have been killed.
	ends []int
}

func (p *printer) pick(all []string) string { return all[p.random.IntN(len(all))] }

func (p *printer) word(least, most int) string {
	characters := strings.Split(`abcdefXYZ0123456789-_=+/\"'<>&%$#@!~.:;,mK[] é€`, "")

	var word strings.Builder
	for range least + p.random.IntN(most-least+1) {
		word.WriteString(p.pick(characters))
	}

	return word.String()
}

// secret prints a secret in some form, with colours and other things in it that a
// terminal does not show, and wrapped.
func (p *printer) secret(secret string) {
	noise := []string{
		"\x1b[31m", "\x1b[0m", "\x1b(B", "\x00", "\u202e", "\x1b]0;t\x07", "\r", "x\b",
		"\n  ", "\r\n\t", "\n\x1b[2m    ", "\x1b[K\r\n\x1b[2K", "\nxxx\r", "\n 10%\r 20%\r", "  \n", " \x1b[0m \t\r\n ", "x\b \b", "\n  \x1b[1;2\x1b[m  ",
	}

	name := p.pick([]string{"plain", "plain", "JSON", "Go", "query", "path", "HTML", "shell", "base64"})

	form := forms[name]
	if name == "base64" {
		secret, form = form(secret), unchanged
	}

	// Two line breaks in a row would end the paragraph.
	wrapped := false

	for _, char := range secret {
		if char == ' ' && !wrapped && p.random.IntN(2) == 0 {
			p.text.WriteRune('\n')

			wrapped = true

			continue
		}

		p.text.WriteString(form(string(char)))
		p.ends = append(p.ends, p.text.Len())

		wrapped = wrapped && char == ' '
		if !wrapped && p.random.IntN(6) == 0 {
			sequence := p.pick(noise)
			p.text.WriteString(sequence)

			wrapped = strings.Contains(sequence, "\n")
		}
	}
}

// requireNothingLeft fails if a part of a secret is in the text in any form. What
// is left may be wrapped.
func requireNothingLeft(t *testing.T, secret, got, output string) {
	t.Helper()

	const part = 8

	joined := func(text string) string { return strings.Join(strings.Fields(text), "") }

	for name, form := range forms {
		secret := []rune(joined(secret))
		if name == "base64" {
			secret, form = []rune(form(string(secret))), unchanged
		}

		for i := range len(secret) - part + 1 {
			if left := form(string(secret[i : i+part])); strings.Contains(joined(got), left) {
				t.Fatalf("%s form %q of %q is in %q, from %q", name, left, string(secret), got, output)
			}
		}
	}
}

// Secrets are printed in every form, after broken sequences, and the output is cut.
func TestNoSecretIsEverLeft(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(20261230, 4)) //nolint:gosec // The test has to repeat itself.

	for range 1000 {
		output := printer{random: random}

		secrets := map[string]string{}
		for i := range 1 + random.IntN(4) {
			secrets[fmt.Sprintf("K%d", i)] = "s" + output.word(7, 30) + "e"
		}

		for range 1 + random.IntN(8) {
			output.text.WriteString(output.word(0, 12))
			output.text.WriteString(output.pick([]string{"", "", "\x1b", "\x1b[", "\x1b[1;2", "\x1b]0;", "\x1b(", "\u009b3", "\u202e", "\r"}))
			output.secret(secrets[fmt.Sprintf("K%d", random.IntN(len(secrets)))])
		}

		text := output.text.String()
		if random.IntN(2) == 0 {
			text = text[:output.ends[len(output.ends)-1-random.IntN(8)]]
		}

		got := cleaned(t, secrets, text)
		for _, secret := range secrets {
			requireNothingLeft(t, secret, got, text)
		}
	}
}
