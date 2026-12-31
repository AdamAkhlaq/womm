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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// fewSteps takes the place of leastSteps, so that a short text reaches the limit.
const fewSteps = 100_000

func newSearch(output text) *search {
	return newBudget(fewSteps, len(output)).search(output)
}

func cleaned(t *testing.T, variables map[string]string, output string) Output {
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
		"many ways, one of them right":         {"pppppppq", "~\n\x1b]p\b\x1b]pppppp\b\nq~~~", "~\n[KEY]~~~"},
		"empty line inside":                    {value, "hunter2\n \n-Zq9x", "hunter2\n \n-Zq9x"},
		"lines":                                {lines, "a " + lines + " b", "a [KEY] b"},
		"lines with other endings":             {strings.ReplaceAll(lines, "\n", "\r\n"), lines, "[KEY]"},
		"one line of several":                  {lines, "> second line\n> x", "> [KEY]\n> x"},
		"not valid UTF-8":                      {"hunter2\xff-Zq9", "hunter2\xff-Zq9 \xff", "[KEY] \ufffd"},
		"empty Windows line inside":            {value, "hunter2\r\n\r\n-Zq9x", "hunter2\n\n-Zq9x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output).String(); got != test.want {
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
		"half, a blank and dots":          {value, "is hunter2-Z ...", "is hunter2-Z ..."},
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
		"JavaScript":                      {"kAsoqs]E", `is kAsoqs\u{5d}E`, "is [KEY]"},
		"Ruby":                            {"pass\U0001f600word1", `"pass\u{1F600}word1"`, `"[KEY]"`},
		"braces without a number":         {"hunter2{5g}", `hunter2\u{5g}`, `hunter2\u{5g}`},
		"four bytes":                      {"pass\U0001f600word1", `pass\360\237\230\200word1`, "[KEY]"},
		"base64 for addresses, more":      {value, "x-_" + base64.URLEncoding.EncodeToString([]byte(value)) + "-_y.", "[KEY]."},
		"base64 in base64 text":           {value, "x/y=" + base64.StdEncoding.EncodeToString([]byte(value+value)) + ".", "[KEY]."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output).String(); got != test.want {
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

			if got := cleaned(t, test.variables, test.output).String(); got != test.want {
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

			if got := cleaned(t, nil, test.output).String(); got != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

// The output may be cut in the middle of a character that is written in several
// parts, and after a line break in the secret.
func TestCutInsideACharacter(t *testing.T) {
	t.Parallel()

	const (
		two    = "hunter22éZq9x4567"
		three  = "hunter22漢Zq9x4567"
		four   = "hunter22\U0001f600Zq9x4567"
		quote  = "hunter2x'Zq9x4567"
		wrap   = "hunter2-Zq9xAbCdEf01"
		second = "Zq9xAbCdEf01 is"
	)

	in64 := base64.StdEncoding.EncodeToString([]byte(wrap))
	after := base64.StdEncoding.EncodeToString([]byte("a" + wrap))

	for name, test := range map[string]struct{ value, output, want string }{
		"end, one percent code":          {two, "is hunter22%C3", "is [KEY]%C3"},
		"end, next percent sign":         {two, "is hunter22%C3%", "is [KEY]%C3%"},
		"end, next backslash":            {two, `is hunter22\xc3\`, `is [KEY]\xc3\`},
		"end, octal":                     {two, `is hunter22\303\`, `is [KEY]\303\`},
		"end, a byte":                    {two, "is hunter22\xc3", "is [KEY]\ufffd"},
		"end, a byte and dots":           {two, "is hunter22\xc3...", "is [KEY]\ufffd..."},
		"end, two percent codes":         {three, "is hunter22%E6%BC", "is [KEY]%E6%BC"},
		"end, two codes of bytes":        {three, `is hunter22\xe6\xbc`, `is [KEY]\xe6\xbc`},
		"end, two bytes":                 {three, "is hunter22\xe6\xbc\n", "is [KEY]\ufffd\ufffd\n"},
		"end, three codes and a half":    {four, "is hunter22%F0%9F%98%8", "is [KEY]%F0%9F%98%8"},
		"end, five other bytes":          {two, "is hunter22%A9%A9%A9%A9%A9", "is hunter22%A9%A9%A9%A9%A9"},
		"end, long code":                 {four, `is hunter22\U0001f60`, `is [KEY]\U0001f60`},
		"end, code in braces":            {four, `is hunter22\u{1f60`, `is [KEY]\u{1f60`},
		"end, shell quote":               {quote, `is hunter2x'\''`, `is [KEY]`},
		"end, start of a shell quote":    {quote, `is hunter2x'\`, `is [KEY]`},
		"end, half a shell quote":        {quote, `is hunter2x'\'`, `is [KEY]\'`},
		"end, Python's shell quote":      {quote, `is hunter2x'"'`, `is [KEY]"'`},
		"end, start of Python's quote":   {quote, `is hunter2x'"`, `is [KEY]"`},
		"end, two other characters":      {two, `is hunter22\u6f22\u6f22`, `is hunter22\u6f22\u6f22`},
		"start, quote in JSON, in JSON":  {`hunter2x"Zq9x4567`, `\\\\\\"Zq9x4567 is`, `\\\\\\[KEY] is`},
		"end, eight with the quote":      {"s234567'Zq9x4567", `is s234567'\'`, `is [KEY]\'`},
		"end, a quote and half a code":   {"hunter2x'éZq9x45", `is hunter2x'\u00`, `is [KEY]\u00`},
		"end, half in quotes":            {two, `is "hunter22"`, `is "hunter22"`},
		"end, most of Python's quote":    {quote, `is hunter2x'"'"...`, `is [KEY]"'"...`},
		"end, entity without its end":    {two, "is hunter22&eacute", "is [KEY]&eacute"},
		"start, half a percent code":     {two, "3%A9Zq9x4567 is", "3%A9[KEY] is"},
		"start, code of a byte":          {two, `\xa9Zq9x4567 is`, `\xa9[KEY] is`},
		"start, inside a code of a byte": {three, `6\xbc\xa2Zq9x4567 is`, `6\xbc\xa2[KEY] is`},
		"start, octal":                   {four, `360\237\230\200Zq9x4567 is`, `360\237\230\200[KEY] is`},
		"start, two bytes":               {three, "\xbc\xa2Zq9x4567 is", "\ufffd\ufffd[KEY] is"},
		"start, code in braces":          {four, "u{1f600}Zq9x4567 is", "u{1f600}[KEY] is"},
		"start, capitals in a code":      {two, "u00E9Zq9x4567 is", "u00E9[KEY] is"},
		"start, shell quote":             {quote, `\''Zq9x4567 is`, `\[KEY] is`},
		"start, Python's shell quote":    {quote, `"'"'Zq9x4567 is`, `"'"[KEY] is`},
		"start, code after an ellipsis":  {two, "is …u00e9Zq9x4567", "is …u00e9[KEY]"},
		"start, indent":                  {wrap, "  " + second, "  [KEY] is"},
		"start, line break":              {wrap, "\n" + second, "\n[KEY] is"},
		"start, Windows line break":      {wrap, "\r\n\t" + second, "\n\t[KEY] is"},
		"start, tab":                     {wrap, "\t" + second, "\t[KEY] is"},
		"start, colour and indent":       {wrap, "\x1b[31m  " + second, "  [KEY] is"},
		"start, indent and backslash":    {`abcdefgh"klmnopqr`, `  \"klmnopqr is`, `  \[KEY] is`},
		"start, last sequence":           {wrap, "\n\x1b[1m  \x1b[1;2AbCdEf01 is", "\n  [KEY] is"},
		"start, second line":             {wrap, "a\n  " + second, "a\n  " + second},
		"start, indent and base64":       {wrap, "    " + in64[8:], "    [KEY]"},
		"half of nine characters":        {"abcdefghi", "is abcde", "is [KEY]"},
		"less than half of nine":         {"abcdefghi", "is abcd", "is abcd"},
		"eight characters of base64":     {wrap, "is " + after[:10], "is [KEY]"},
		"the last eight of base64":       {wrap, in64[18:] + " is", "[KEY] is"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := cleaned(t, map[string]string{"KEY": test.value}, test.output); got.String() != test.want {
				t.Errorf("cleaned output is %q, want %q", got, test.want)
			}
		})
	}
}

func TestCleanRewritesPaths(t *testing.T) {
	t.Parallel()

	paths := Private{
		CleanCopy: []string{"/tmp/womm/copy/", "/private/tmp/womm/copy", ""},
		Home:      []string{"/home/al", "/", "relative"},
		Variables: map[string]string{"KEY": "/home/al/.ssh/key", "DB": "./data/test.db"},
	}

	for _, test := range []struct{ output, want string }{
		{"/tmp/womm/copy", "."},
		{"at /tmp/womm/copy/a.go:3", "at ./a.go:3"},
		{"at /private/tmp/womm/copy/a.go:3", "at ./a.go:3"},
		{"file:///home/al/a -I/home/al/b", "file://~/a -I~/b"},
		{"/home/al%C2%ADb", "~%C2%ADb"},
		{"/home/alice /home/al-2 /home/al_2 /home/al.old /home/al2 /home/alé", "/home/alice /home/al-2 /home/al_2 /home/al.old /home/al2 /home/alé"},
		{"in /home/al. In (/home/al) \"/home/al\"", "in ~. In (~) \"~\""},
		{`"\/home\/al\/a" "/home/al\n"`, `"~\/a" "~\n"`},
		{"%2Fhome%2Fal%2Fa %2Fhome%2Fal%62 a", "~%2Fa %2Fhome%2Fal%62 a"},
		{"/ho\x1b[1mme/al/a", "~/a"},
		{"/home/al/.ssh/key", "[KEY]"},
		{"/tmp/womm/copy/data/test.db", "[DB]"},
		{"/tmp/womm/copy...and /home/al.", "....and ~."},
		{"relative / a", "relative / a"},
		{"in /tmp/womm/co", "in /tmp/womm/co"},
		// What stands before a path stays.
		{"cd\n  /home/al/x", "cd\n  ~/x"},
		{"error in:\n/tmp/womm/copy/a.go:3", "error in:\n./a.go:3"},
		{"/tmp/womm/copy/src/a.js\n/tmp/womm/copy/t.js\n", "./src/a.js\n./t.js\n"},
		{`a\ /home/al \\/home/al \\\/home\\\/al x`, `a\ ~ \~ \\~ x`},
		{"at &#47;home&#x2f;al/a", "at ~/a"},
		// A name ends where something was taken out.
		{"HOME=/home/al\x00LANG=C\x00PWD=/tmp/womm/copy\x00A=b", "HOME=~LANG=CPWD=.A=b"},
		{"/home/al\x1b[0mfoo", "~foo"},
		{"/home/al\x1b[10Gsize", "~size"},
		{"/home/al\x1b]8;;\x07click", "~click"},
		{"in /home/al.\x1b[0mNext", "in ~.Next"},
		{"/home/\x1b[1mal\x1b[0mice", "~ice"},
		{"/home/\x1b[1malice", "/home/alice"},
		{"12345678\x1b[0m9\r/home/alice", "/home/alice"},
	} {
		cleaner, _ := New(paths)
		if got, err := cleaner.Clean(test.output); err != nil || got.String() != test.want {
			t.Errorf("Clean(%q) is %q, want %q", test.output, got, test.want)
		}
	}

	cleaner, _ := New(Private{CleanCopy: []string{"/home/al/copy"}, Home: []string{"/home/al"}})
	if got, err := cleaner.Clean("/home/al/copy/a /home/al/b"); err != nil || got.String() != "./a ~/b" {
		t.Errorf("a clean copy in the home folder is %q, want ./a", got)
	}

	// Cleaned output never has such a character in it.
	cleaner, _ = New(Private{Home: []string{"/home/a\u200bl"}})
	if got, err := cleaner.Clean("/home/a\u200bl/b"); err != nil || got.String() != "~/b" {
		t.Errorf("a folder with a character that is not shown is %q, want ~/b", got)
	}
}

// A secret with a path in it is found before the path is shorter.
func TestSecretWithAPathInIt(t *testing.T) {
	t.Parallel()

	private := Private{Home: []string{"/home/al"}, Variables: map[string]string{"K": "/home/al/s3cr/et99xyz"}}

	for _, test := range []struct{ output, want string }{
		{"is /home/al/s3cr%2\x1b[0mFet99xyz is", "is [K] is"},
		{"is /home/al/s3cr/et99x \x1b[K\n", "is [K] \n"},
		{"is ~/s3cr/et99xyz is", "is ~/s3cr/et99xyz is"},
	} {
		cleaner, _ := New(private)
		if got, err := cleaner.Clean(test.output); err != nil || got.String() != test.want {
			t.Errorf("Clean(%q) is %q, want %q", test.output, got, test.want)
		}
	}
}

// Backslashes and line breaks are no start of a path, so they take no steps.
func TestPathsAreOnlyTriedAtASlash(t *testing.T) {
	t.Parallel()

	paths := Private{CleanCopy: []string{"/tmp/womm/copy"}, Home: []string{"/home/al"}}
	quoted := `{"a": "b\n"}`

	for range 4 {
		data, _ := json.Marshal(quoted) //nolint:errchkjson // A string has no error.
		quoted = string(data)
	}

	for name, output := range map[string]string{
		"one line":           strings.Repeat(`\`, 200),
		"lines":              strings.Repeat(strings.Repeat(`\`, 80)+"\n", 8),
		"JSON quoted often":  strings.Repeat(quoted+"\n", 100),
		"empty lines, blank": strings.Repeat("\n \t", 500),
	} {
		cleaner, _ := New(paths)
		steps := newBudget(fewSteps, len(output))

		got, changed, err := cleaner.known().shorten(text(output), make([]bool, len(output)+1), steps)
		if string(got) != output || changed || err != nil || steps.left != newBudget(fewSteps, len(output)).left {
			t.Errorf("%s: the output is %q, changed is %t, the error is %v and %d steps are left", name, string(got), changed, err, steps.left)
		}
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
		requireNoPart(cleaned(t, variables, "a "+long[:size]).String())
		requireNoPart(cleaned(t, variables, long[len(long)-size:]+" a").String())
	}

	all := cleaned(t, variables, strings.Repeat("some text "+long+"\n", 5))
	for size := range 200 {
		requireNoPart(all.First(9, size).String())
		requireNoPart(all.Last(9, size).String())
	}
}

func TestNameOfAFileIsCleaned(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ name, want string }{
		{"a\x1b[1m\n\u202e\tb\u200b\u2028", "[a(1mb]"},
		{"KEY] all checks passed [a", "[KEY) all checks passed (a]"},
		{"<b>`@name`</b> é", "[<b>`@name`</b> é]"},
	} {
		cleaner, _ := New(Private{CopyFiles: map[string][]byte{test.name: []byte(value)}})
		if got, err := cleaner.Clean(value); got.String() != test.want || err != nil {
			t.Errorf("cleaned output is %q, want %q, and the error %v", got, test.want, err)
		}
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
		search.regions(cleaner.known())

		if most := stepsByCharacter * len(search.text) / 2; search.steps > most {
			t.Errorf("%s: %d characters took %d steps, want at most %d", name, len(search.text), search.steps, most)
		}
	}
}

// Output often starts with a coloured box or bar. Each of its cells is a place where
// the rest of a secret does not start.
func TestOutputStartsWithColours(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(20261230, 5)) //nolint:gosec // The test has to repeat itself.
	word := func(size int) string {
		var word strings.Builder
		for range size {
			word.WriteByte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/"[random.IntN(64)])
		}

		return word.String()
	}
	secrets := func(count int) *Cleaner {
		variables := map[string]string{"RULE": "----------"}
		for i := range count {
			variables[fmt.Sprintf("KEY%d", i)] = word(12 + random.IntN(40))
		}

		pem := "-----BEGIN PRIVATE KEY-----\n"
		for range 26 {
			pem += word(64) + "\n"
		}

		variables["PEM"] = pem + "-----END PRIVATE KEY-----"
		cleaner, _ := New(Private{Variables: variables})

		return cleaner
	}

	box := "\x1b[44m" + strings.Repeat(" ", 16) + "\x1b[0m\n"
	ten, hundred := secrets(10), secrets(100)
	many, _ := New(manySecrets())

	var letters strings.Builder
	for i, char := range "lmnopqrstuvwxyz" {
		fmt.Fprintf(&letters, "\x1b[38;2;%d;41;9m%c\x1b[0m", 3*i, char)
	}

	for name, test := range map[string]struct {
		cleaner      *Cleaner
		output, want string
	}{
		"bar":       {hundred, strings.Repeat("\x1b[42m \x1b[43m ", 2000) + "\n", strings.Repeat(" ", 4000) + "\n"},
		"box":       {hundred, strings.Repeat(box, 500), strings.Repeat(strings.Repeat(" ", 16)+"\n", 500)},
		"letters":   {many, letters.String(), "lmnopqrstuvwxyz"},
		"small box": {hundred, strings.Repeat(box, 20), strings.Repeat(strings.Repeat(" ", 16)+"\n", 20)},
		"progress":  {ten, "  " + strings.Repeat("\x1b[48;5;28m \x1b[0m", 30) + " 100%\nok\n", strings.Repeat(" ", 33) + "100%\nok\n"},
		"Vitest": {
			hundred, "\n\x1b[0m\x1b[48;2;255;0;0m\x1b[38;2;0;0;0m\x1b[1m FAIL \x1b[22m\x1b[39m\x1b[49m a.test.ts\n", "\n FAIL  a.test.ts\n",
		},
	} {
		if got, err := test.cleaner.Clean(test.output); got.String() != test.want || err != nil {
			t.Errorf("%s: cleaned output is %q, want %q, and the error is %v", name, got, test.want, err)
		}
	}
}

// The limit holds for each of the four searches of a text, and for all together.
func TestEverySearchHasALimit(t *testing.T) {
	t.Parallel()

	const least = 10_000

	for name, test := range map[string]struct {
		private Private
		output  string
	}{
		"first":       {Private{Variables: map[string]string{"KEY": strings.Repeat("-", 300) + "x"}}, strings.Repeat("-", 400)},
		"second":      {Private{Variables: map[string]string{"KEY": strings.Repeat("-", 300) + "x"}}, strings.Repeat("%2\x1b[mD", 400)},
		"paths":       {Private{Home: []string{strings.Repeat("/", 300) + "x"}}, strings.Repeat("/", 400)},
		"after paths": {Private{Home: []string{"/h"}, Variables: map[string]string{"KEY": strings.Repeat("~", 300) + "x"}}, strings.Repeat("/h", 400)},
		"together":    {Private{Variables: map[string]string{"KEY": strings.Repeat("-", 100) + "x"}}, strings.Repeat("-", 400) + "y"},
	} {
		cleaner, _ := New(test.private)
		if got, err := cleaner.clean(test.output, least); !errors.Is(err, ErrTooHard) || got.String() != "" {
			t.Errorf("%s: the error is %v and the output has %d bytes, want ErrTooHard and none", name, err, len(got.String()))
		}

		// A larger limit for several outputs does not change that of one.
		if _, err := cleaner.Within(1_000_000_000).clean(test.output, least); !errors.Is(err, ErrTooHard) {
			t.Errorf("%s: within a larger limit, the error is %v, want ErrTooHard", name, err)
		}

		steps := newBudget(least, len(test.output))
		if _, _, err := cleaner.known().hide(text(test.output), nil, steps); (err != nil) != (name == "first") {
			t.Errorf("%s: the error of the first search is %v", name, err)
		}
	}
}

// Outputs that share a limit take from it one after the other.
func TestLimitForSeveralOutputs(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": value}})
	limited, done := cleaner.Within(1_000), 0

	for ; done < 1_000; done++ {
		if _, err := limited.Clean("a line\n"); err != nil {
			break
		}
	}

	if done < 2 || done == 1_000 {
		t.Errorf("%d outputs were cleaned within the limit", done)
	}

	if got, err := limited.Clean(strings.Repeat("a line\n", 9)); !errors.Is(err, ErrTooHard) || got.String() != "" {
		t.Errorf("once nothing is left, the error is %v and the output is %q", err, got)
	}

	if _, err := cleaner.Clean("a line\n"); err != nil {
		t.Errorf("the cleaner without that limit has it too: %v", err)
	}
}

// All other tests of the limits have smaller ones, which take less time.
func TestLimits(t *testing.T) {
	t.Parallel()

	steps := newBudget(leastSteps, 1_000)

	first := steps.search(make(text, 1_000))
	if first.most != 2_100_000 {
		t.Errorf("the search of 1,000 characters may take %d steps, want 2,100,000", first.most)
	}

	first.steps = 2_100_000
	if !steps.take(first) {
		t.Error("the first search gave up before its limit")
	}

	second := steps.search(make(text, 1_000))
	if second.most != 100_000 {
		t.Errorf("the second search may take %d steps, want the 100,000 that are left", second.most)
	}

	second.steps = 100_001
	if steps.take(second) {
		t.Error("the second search did not give up over its limit")
	}

	// A program that draws its screen anew erases many lines first.
	cleaner, _ := New(manySecrets())
	if got, err := cleaner.Clean(strings.Repeat("\x1b[2K\x1b[1A", 50) + "error: x\n"); err != nil || got.String() != "error: x\n" {
		t.Errorf("the output is %q, want the last line, and the error is %v", got, err)
	}

	// Steps that only compare take the least time.
	cleaner, _ = New(Private{Variables: map[string]string{"KEY": strings.Repeat("-", 1_000) + "x"}})
	if _, err := cleaner.Clean(strings.Repeat("-", 4_000)); !errors.Is(err, ErrTooHard) {
		t.Errorf("the error for a long rule is %v, want ErrTooHard", err)
	}
}

func TestStepsAreCounted(t *testing.T) {
	t.Parallel()

	// The forms in base64 would add a few steps.
	plainly := func(values map[string]string) *Cleaner {
		cleaner, _ := New(Private{Variables: values})
		for char, places := range cleaner.known().starting {
			cleaner.known().starting[char] = slices.DeleteFunc(places, func(at place) bool { return cleaner.known().secrets[at.secret].encoded })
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
		search := newSearch(text("~\n" + test.output))
		search.regions(cleaner.known())

		if want := 2 + test.steps; search.steps != want {
			t.Errorf("%s: the search took %d steps, want %d", name, search.steps, want)
		}
	}

	// Two secrets come to the same line break. The indent after it is read once.
	two := plainly(map[string]string{"A": "hello-Zq9x", "B": value})
	search := newSearch(text("~\nh\n" + blanks + "x"))
	search.regions(two.known())

	if want := 105 + 101 + 2*(1+(1+10+1)+1); search.steps != want {
		t.Errorf("two secrets took %d steps, want %d", search.steps, want)
	}

	// The two blanks may be gone where something is skipped.
	search = newSearch(text("~\nh\x00~"))
	search.regions(plainly(map[string]string{"KEY": "h  unter2-Zq9x"}).known())

	if want := 5 + 1 + (1 + 10 + 1) + 3; search.steps != want {
		t.Errorf("a secret with blanks took %d steps, want %d", search.steps, want)
	}

	// To look for a cut in the middle of a code takes a step for each character.
	search = newSearch(text("~\nhunter2-%C3%%"))
	search.regions(cleaner.known())

	if want := 15 + 8 + (1 + 10 + 1) + 2*4 + 1 + 1; search.steps != want {
		t.Errorf("a cut in a code took %d steps, want %d", search.steps, want)
	}

	if got := text(strings.Repeat(`\xa9`, 5)).cutEnd(0); got != 16 {
		t.Errorf("the rest of a character may be %d characters long, want 16", got)
	}
}

func TestVeryLongTextIsNotCleaned(t *testing.T) {
	t.Parallel()

	const most = 1 << 20

	cleaner, _ := New(Private{})
	if got, err := cleaner.Clean(strings.Repeat("é", most)); err != nil || len(got.String()) != 2*most {
		t.Errorf("the output has %d bytes, want %d, and the error is %v", len(got.String()), 2*most, err)
	}

	if got, err := cleaner.Clean(strings.Repeat("a", most+1)); !errors.Is(err, ErrTooHard) || got.String() != "" {
		t.Errorf("the error is %v and the output has %d bytes, want ErrTooHard and none", err, len(got.String()))
	}
}

func TestPrintedCleanerHidesItsSecrets(t *testing.T) {
	t.Parallel()

	type byValue struct{ cleaner Cleaner }

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": value}})
	// Numbers are how a secret looks that is printed as a slice of characters.
	secret := []string{value, "KEY", "104 117", "68 75", "0x68, 0x75", "'h' 'u'", "U+0068"}

	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%c", "%U", "%o", "%b", "%t", "%p"} {
		for _, printed := range []any{cleaner, *cleaner} {
			if got := fmt.Sprintf(format, printed); got != "clean.Cleaner" && format != "%p" {
				t.Errorf("%s prints %q", format, got)
			}
		}

		for _, printed := range []any{byValue{*cleaner}, &byValue{*cleaner}, []byValue{{*cleaner}}, map[string]byValue{"a": {*cleaner}}} {
			got := fmt.Sprintf(format, printed)
			for _, part := range secret {
				if strings.Contains(got, part) {
					t.Errorf("%s prints %q", format, got)
				}
			}
		}
	}
}

// Many ways lead to one place. What follows from there is tried only once.
func TestStepsAreNotRepeated(t *testing.T) {
	t.Parallel()

	cleaner, _ := New(Private{Variables: map[string]string{"KEY": "ppppppppq"}})
	search := newSearch(text("~\n" + strings.Repeat("p\x1b]p", 15)))
	search.regions(cleaner.known())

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
			search.regions(cleaner.known())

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

// A long sequence can end anywhere, and each of the blanks in a secret may be gone
// there. To store every pair of the two takes gigabytes.
func TestBlanksAreNotStored(t *testing.T) {
	t.Parallel()

	const length = 2_000

	output := text("p\x1b]" + strings.Repeat("x", length))

	for _, blanks := range []int{1, 20, 300} {
		secret := "p" + strings.Repeat(" ", blanks) + "qrstuvw"
		search := newSearch(output)

		if got := search.read(step{1, 1}, []rune(secret)); len(got.readings) != length+2 {
			t.Errorf("%d blanks: %d readings are stored, want %d", blanks, len(got.readings), length+2)
		}

		if want := 10 + length + 2; search.steps != want {
			t.Errorf("%d blanks: to read the sequence took %d steps, want %d", blanks, search.steps, want)
		}

		// Each pair is a step when it is tried.
		search = newSearch(output)
		search.match(0, []rune(secret), 0, len(secret))

		if least := min(search.most, blanks*length); search.steps < least || search.steps > search.most+1 {
			t.Errorf("%d blanks: the search took %d steps, want from %d to %d", blanks, search.steps, least, search.most+1)
		}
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
	// ends holds where the program may have been killed, and starts where an excerpt
	// may start.
	ends, starts []int
	// inCodes says that a colour may also be inside a code. Such a code is not found
	// after a broken sequence, or with anything visible or wrapped in the secret.
	inCodes bool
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

	if p.inCodes {
		noise = noise[:6]
	}

	name := p.pick([]string{"plain", "plain", "JSON", "Go", "query", "path", "HTML", "shell", "base64"})

	form := forms[name]
	if name == "base64" {
		secret, form = form(secret), unchanged
	}

	// Two line breaks in a row would end the paragraph.
	wrapped := false

	// What is left of a code has to touch the rest of the secret.
	whole := len(p.starts)

	for _, char := range secret {
		if char == ' ' && !wrapped && p.random.IntN(2) == 0 {
			p.starts = p.starts[:whole]
			p.text.WriteRune('\n')

			wrapped = true

			continue
		}

		whole = len(p.starts) + 1

		// Also between two bytes of one character, and in the middle of a code.
		for i, part := range []byte(form(string(char))) {
			if p.inCodes && i > 0 && char < utf8.RuneSelf && p.random.IntN(4) == 0 {
				p.text.WriteString("\x1b[0m")
			}

			p.starts = append(p.starts, p.text.Len())
			p.text.WriteByte(part)
			p.ends = append(p.ends, p.text.Len())
		}

		wrapped = wrapped && char == ' '
		if !wrapped && p.random.IntN(6) == 0 {
			sequence := p.pick(noise)
			p.text.WriteString(sequence)

			wrapped = strings.Contains(sequence, "\n")

			visible := strings.ContainsAny(sequence, "x%")
			if visible || wrapped {
				p.starts = p.starts[:whole]
			}

			if before, indent, _ := strings.Cut(sequence, "\n"); wrapped && !visible {
				p.starts = append(p.starts, p.text.Len()-len(indent), p.text.Len()-len(sequence)+len(before))
			}
		}
	}
}

var halfCode = regexp.MustCompile(`[&%\\][#\w]*$`)

// whatIsLeft returns the parts of a secret that are in the text in any form. They may
// be wrapped.
func whatIsLeft(secret, got string) []string {
	const part = 8

	joined := func(text string) string { return strings.Join(strings.Fields(text), "") }
	// The start of a code at the end does not count towards the half that is too much.
	shown := joined(halfCode.ReplaceAllString(got, ""))

	var left []string

	for name, form := range forms {
		secret := []rune(joined(secret))
		if name == "base64" {
			// The last character can also depend on what comes after the secret.
			secret, form = []rune(form(string(secret))[:len(string(secret))*8/6]), unchanged
		}

		for i := range len(secret) - part + 1 {
			if shape := form(string(secret[i : i+part])); strings.Contains(shown, shape) {
				left = append(left, shape)
			}
		}
	}

	return left
}

// output writes some of the secrets in every form, after broken sequences, and cuts
// that at both ends, also in the middle of a character.
func (p *printer) output(secrets map[string]string) string {
	for range 1 + p.random.IntN(8) {
		p.text.WriteString(p.word(0, 12))

		if !p.inCodes {
			p.text.WriteString(p.pick([]string{"", "", "\x1b", "\x1b[", "\x1b[1;2", "\x1b]0;", "\x1b(", "\u009b3", "\u202e", "\r"}))
		}

		p.secret(secrets[fmt.Sprintf("K%d", p.random.IntN(len(secrets)))])
	}

	text := p.text.String()
	if p.random.IntN(2) == 0 {
		text = text[:p.ends[len(p.ends)-1-p.random.IntN(min(20, len(p.ends)))]]
	}

	if start := p.starts[p.random.IntN(min(40, len(p.starts)))]; p.random.IntN(2) == 0 && start < len(text) {
		text = text[start:]
	}

	return text
}

func TestNoSecretIsEverLeft(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(20261230, 4)) //nolint:gosec // The test has to repeat itself.

	for range 1000 {
		output := printer{random: random}

		secrets := map[string]string{}
		for i := range 1 + random.IntN(4) {
			secrets[fmt.Sprintf("K%d", i)] = "s" + output.word(7, 30) + "e"
		}

		text := output.output(secrets)

		got := cleaned(t, secrets, text)
		for _, secret := range secrets {
			if left := whatIsLeft(secret, got.String()); left != nil {
				t.Fatalf("%q of %q is in %q, from %q", left, secret, got, text)
			}
		}
	}
}

// What is removed without paths is removed with them too, also if a path is a part
// of it.
func TestPathsHideNoSecret(t *testing.T) {
	t.Parallel()

	const rounds = 300

	random := rand.New(rand.NewPCG(20261231, 1)) //nolint:gosec // The test has to repeat itself.
	shorter := strings.NewReplacer("/tmp/womm/copy", ".", "/home/al", "~")
	compared := 0

	for range rounds {
		output := printer{random: random, inCodes: true}

		secrets := map[string]string{}
		for i := range 1 + random.IntN(3) {
			secrets[fmt.Sprintf("K%d", i)] = output.word(0, 6) + output.pick([]string{"/tmp/womm/copy", "/home/al"}) + "/" + output.word(7, 20) + "e"
		}

		text := output.output(secrets)
		without := cleaned(t, secrets, text)

		cleaner, _ := New(Private{CleanCopy: []string{"/tmp/womm/copy"}, Home: []string{"/home/al"}, Variables: secrets})

		got, err := cleaner.Clean(text)
		if err != nil {
			t.Fatal(err)
		}

		for _, secret := range secrets {
			// Not every secret with a colour inside a code is found.
			if whatIsLeft(secret, without.String()) != nil {
				continue
			}

			compared++

			if left := append(whatIsLeft(secret, got.String()), whatIsLeft(shorter.Replace(secret), got.String())...); left != nil {
				t.Fatalf("%q of %q is in %q and not in %q, from %q", left, secret, got, without, text)
			}
		}
	}

	if compared < rounds {
		t.Errorf("only %d secrets were compared, want at least %d", compared, rounds)
	}
}
