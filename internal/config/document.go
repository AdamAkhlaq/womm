package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const (
	tagMessage    = `this starts with "!", which YAML reads as a tag, and womm does not accept tags. If it is a pattern or other text, put all of it in quotes, as in "!src/generated/**"`
	anchorMessage = `this starts with "&", which YAML reads as an anchor, and womm does not accept anchors. If it is text, put all of it in quotes. Otherwise remove the anchor and write the value out wherever it is needed`
	aliasMessage  = `this starts with "*", which YAML reads as an alias, and womm does not accept aliases. If it is a pattern or other text, put all of it in quotes, as in "**/*.go". Otherwise write the value out in full`
	emptyMessage  = "the file has no settings. Add at least a version and one check"
)

// readDocument returns the top node of the only YAML document in data, or nil
// if there is none to read. Problems may accompany a node.
func readDocument(data []byte) (*yaml.Node, []Problem) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	// The YAML library reports unreadable characters without a position.
	if problem, found := findUnreadable(data); found {
		return nil, []Problem{problem}
	}

	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return nil, []Problem{syntaxProblem(data, err)}
	}

	var first, second yaml.Node

	err = loader.Load(&first)
	if errors.Is(err, io.EOF) {
		return nil, []Problem{{Line: 1, Column: 1, Message: emptyMessage}}
	}

	if err != nil {
		return nil, []Problem{syntaxProblem(data, err)}
	}

	var problems []Problem

	err = loader.Load(&second)
	switch {
	case err == nil:
		problems = append(problems, problemAt(&second, `a second YAML document starts here, and womm.yml may hold only one. Remove the "---" or "..." line, or everything after it`))
	case !errors.Is(err, io.EOF):
		problems = append(problems, syntaxProblem(data, err))
	}

	return first.Content[0], problems
}

func problemAt(node *yaml.Node, format string, args ...any) Problem {
	return Problem{Line: node.Line, Column: node.Column, Message: fmt.Sprintf(format, args...)}
}

func findUnreadable(data []byte) (Problem, bool) {
	line, column := 1, 1

	for rest := data; len(rest) > 0; {
		char, size := utf8.DecodeRune(rest)

		switch {
		case char == utf8.RuneError && size == 1:
			return Problem{line, column, "the file is not valid UTF-8 text here. Save it with the UTF-8 encoding"}, true
		case char < ' ' && char != '\t' && char != '\n' && char != '\r', char == '\ufffe', char == '\uffff':
			return Problem{line, column, fmt.Sprintf("the character %U is not allowed in YAML. Remove it", char)}, true
		case char == '\n':
			line, column = line+1, 1
		default:
			column++
		}

		rest = rest[size:]
	}

	return Problem{}, false
}

// syntaxProblem explains an error from the YAML library. It goes by the
// character the error points at, not the library's wording, which may change.
func syntaxProblem(data []byte, err error) Problem {
	var loadError *yaml.LoadError
	if !errors.As(err, &loadError) || loadError.Mark.Line == 0 {
		return Problem{Line: 1, Column: 1, Message: fmt.Sprintf("the file cannot be read as YAML: %v. Correct it and try again", err)}
	}

	at, start := loadError.Mark, loadError.ContextMark

	if loadError.Stage == yaml.ParserStage {
		if opening := charAt(data, start); opening == '[' || opening == '{' {
			return Problem{at.Line, at.Column, fmt.Sprintf(
				`expected a comma or the end of the "%c" opened on line %d, column %d. Close it, or put a comma between its items`,
				opening, start.Line, start.Column)}
		}
	}

	// The scanner's context is where the unreadable piece of text begins.
	if loadError.Stage == yaml.ScannerStage && start.Line > 0 {
		at = start
	}

	return Problem{max(at.Line, 1), max(at.Column, 1), syntaxMessage(charAt(data, at), loadError.Message)}
}

func syntaxMessage(char rune, detail string) string {
	switch char {
	case '!':
		return tagMessage
	case '&':
		return anchorMessage
	case '*':
		return aliasMessage
	case '\t':
		return "there is a tab here, and YAML does not allow tabs as indentation. Use spaces"
	case '>', '|':
		return fmt.Sprintf(`this starts with "%c", which YAML reads as the start of a block of text. Put all of the value in quotes, as in ">=0.1.0"`, char)
	case '@', '`', '%':
		return fmt.Sprintf(`a value cannot start with "%c" in YAML. Put all of the value in quotes`, char)
	case '"', '\'':
		return fmt.Sprintf("this quoted text cannot be read: %s. Check that the quotes are closed and nothing follows them, and use single quotes if the text contains a backslash", detail)
	case ':':
		return "this colon is not expected here. If it is part of a value, put all of the value in quotes. If it follows the name of a setting, check the indentation"
	default:
		return fmt.Sprintf("this is not valid YAML: %s. Check the indentation and punctuation here and on the line above, and put text that contains special characters in quotes", detail)
	}
}

func charAt(data []byte, mark yaml.Mark) rune {
	lines := bytes.Split(data, []byte("\n"))
	if mark.Line < 1 || mark.Line > len(lines) {
		return 0
	}

	chars := []rune(string(lines[mark.Line-1]))
	if mark.Column < 1 || mark.Column > len(chars) {
		return 0
	}

	return chars[mark.Column-1]
}
