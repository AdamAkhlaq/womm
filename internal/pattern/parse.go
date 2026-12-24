package pattern

import "strings"

const (
	faultEmpty        = `this pattern is empty. Remove it, or write "**" for every file`
	faultBareExclude  = `there is no pattern after the "!". Write what to exclude, as in "!docs/**"`
	faultDoubleNegate = `a pattern can start with only one "!". Remove one, or write "\!" for a name that starts with "!"`
	faultNUL          = `this contains a NUL character, which no path can contain. Remove it`
	faultLeadingSlash = `patterns always start at the repository root. Remove the "/" at the start`
	faultTrailing     = `this ends in white space. Remove it, or put a "\" before the last character if the name really ends that way`
	faultEmptySegment = `there is nothing between two slashes. Write a single "/"`
	faultDot          = `"." is not supported. Write the path from the repository root, as in "src/**", or "**" for every file`
	faultDotDot       = `".." is not supported. Write the path from the repository root`
	faultDoubleStar   = `"**" must stand alone between slashes, as in "src/**/*.go". Write a single "*" to match within a name`
	faultFoldersOnly  = `"**/" at the end leaves out the files directly in the folder. Remove the last "/" to match every file, or write "**/*/" to match only files in folders below`
	faultEndEscape    = `there is nothing after the "\" at the end. Remove it, or write "\\" for a backslash in a name`
	faultSlashEscape  = `a "\" cannot come before a "/". Remove the "\", or write "\\" for a backslash in a name`
	faultUnclosed     = `this "[" has no closing "]". Add it, or write "\[" for a bracket in a name`
	faultClassSlash   = `a "/" cannot be inside "[...]". Remove it, or write "\[" for a bracket in a name`
	faultClassName    = `named classes such as "[[:alpha:]]" are not supported. Write a range such as "[a-zA-Z]", or "\[" for a bracket`
	faultClassRange   = `this "[...]" has a range that runs backwards. Write the lower character first, as in "[a-z]", or "\-" for a dash`
)

type parser struct {
	text string
	at   int
}

// parse returns the compiled pattern, or a message that says what is wrong.
func parse(text string) (compiled pattern, fault string) {
	compiled.text = text

	body, exclude := strings.CutPrefix(text, "!")
	compiled.exclude = exclude

	switch {
	case text == "":
		return compiled, faultEmpty
	case body == "":
		return compiled, faultBareExclude
	case exclude && body[0] == '!':
		return compiled, faultDoubleNegate
	case strings.Contains(body, "\x00"):
		return compiled, faultNUL
	case body[0] == '/':
		return compiled, faultLeadingSlash
	case endsInSpace(body):
		return compiled, faultTrailing
	}

	p := parser{text: body}

	for !p.done() {
		next, fault := p.segment()
		if fault != "" {
			return compiled, fault
		}

		repeated := next.anyDepth && len(compiled.segments) > 0 &&
			compiled.segments[len(compiled.segments)-1].anyDepth
		if !repeated {
			compiled.segments = append(compiled.segments, next)
		}

		if !p.done() {
			p.at++
			compiled.beneath = p.done()
		}
	}

	if last := len(compiled.segments) - 1; compiled.segments[last].anyDepth {
		if compiled.beneath {
			return compiled, faultFoldersOnly
		}

		compiled.segments = compiled.segments[:last]
		compiled.beneath = true
	}

	return compiled, ""
}

func endsInSpace(body string) bool {
	trimmed := strings.TrimRight(body, " \t\r\n")
	if trimmed == body {
		return false
	}

	escapes := len(trimmed) - len(strings.TrimRight(trimmed, `\`))

	return len(body)-len(trimmed) > 1 || escapes%2 == 0
}

func (p *parser) done() bool {
	return p.at == len(p.text)
}

// take returns the next character and moves past it.
func (p *parser) take() rune {
	char, size := decode(p.text[p.at:])
	p.at += size

	return char
}

// segment reads up to the next slash or the end.
func (p *parser) segment() (parsed segment, fault string) {
	rest := p.text[p.at:]
	if rest == "**" || strings.HasPrefix(rest, "**/") {
		p.at += len("**")

		return segment{anyDepth: true}, ""
	}

	var (
		name   strings.Builder
		tokens []token
		glob   bool
	)

	for !p.done() && p.text[p.at] != '/' {
		start := p.at

		next, literal, fault := p.token()
		if fault != "" {
			return segment{}, fault
		}

		if next.star && len(tokens) > 0 && tokens[len(tokens)-1].star {
			return segment{}, faultDoubleStar
		}

		tokens = append(tokens, next)

		if literal {
			name.WriteString(strings.TrimPrefix(p.text[start:p.at], `\`))
		} else {
			glob = true
		}
	}

	if glob {
		return segment{glob: tokens}, ""
	}

	switch name.String() {
	case "":
		return segment{}, faultEmptySegment
	case ".":
		return segment{}, faultDot
	case "..":
		return segment{}, faultDotDot
	}

	return segment{name: name.String()}, ""
}

// token reads one wildcard or one literal character.
func (p *parser) token() (parsed token, literal bool, fault string) {
	switch p.text[p.at] {
	case '*':
		p.at++

		return token{star: true}, false, ""
	case '?':
		p.at++

		return token{negate: true}, false, ""
	case '[':
		p.at++
		parsed, fault = p.class()

		return parsed, false, fault
	}

	char, fault := p.char()

	return token{ranges: []runeRange{{char, char}}}, true, fault
}

// char reads one character, which a backslash may come before.
func (p *parser) char() (char rune, fault string) {
	if p.text[p.at] != '\\' {
		return p.take(), ""
	}

	p.at++

	if p.done() {
		return 0, faultEndEscape
	}

	if p.text[p.at] == '/' {
		return 0, faultSlashEscape
	}

	return p.take(), ""
}

// class reads the rest of a "[...]". As in git, a "]" that comes first and a
// "-" that comes first or last stand for themselves.
func (p *parser) class() (parsed token, fault string) {
	if !p.done() && (p.text[p.at] == '!' || p.text[p.at] == '^') {
		parsed.negate = true
		p.at++
	}

	for first := true; !p.done(); first = false {
		if p.text[p.at] == ']' && !first {
			p.at++

			return parsed, fault
		}

		next, problem := p.classRange()
		if fault == "" {
			fault = problem
		}

		parsed.ranges = append(parsed.ranges, next)
	}

	return token{}, faultUnclosed
}

// classRange reads one character of a class, or a range such as "a-z".
func (p *parser) classRange() (parsed runeRange, fault string) {
	if strings.HasPrefix(p.text[p.at:], "[:") {
		fault = faultClassName
	}

	parsed.low = p.classChar()
	parsed.high = parsed.low

	rest := p.text[p.at:]
	if len(rest) > 1 && rest[0] == '-' && rest[1] != ']' {
		p.at++
		parsed.high = p.classChar()
	}

	switch {
	case fault != "":
	case parsed.low == '/' || parsed.high == '/':
		fault = faultClassSlash
	case parsed.low > parsed.high:
		fault = faultClassRange
	}

	return parsed, fault
}

// classChar reads one character of a class, which a backslash may come before.
// At the end of the text the class is unclosed, and any result will do.
func (p *parser) classChar() rune {
	if p.text[p.at] == '\\' {
		p.at++
	}

	if p.done() {
		return 0
	}

	return p.take()
}
