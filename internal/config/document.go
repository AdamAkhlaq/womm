package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const (
	tagMessage    = `this starts with "!", which YAML reads as a tag, and womm does not accept tags. If it is a pattern or other text, put all of it in quotes, as in "!src/generated/**"`
	anchorMessage = `this starts with "&", which YAML reads as an anchor, and womm does not accept anchors. If it is text, put all of it in quotes. Otherwise remove the anchor and write the value out wherever it is needed`
	aliasMessage  = `this starts with "*", which YAML reads as an alias, and womm does not accept aliases. If it is a pattern or other text, put all of it in quotes, as in "**/*.go". Otherwise write the value out in full`
	emptyMessage  = "the file has no settings. Add at least a version and one check"
)

// missingSpacePattern finds a setting at the start of a line with no space
// after its colon. It leaves out addresses such as http://localhost.
var missingSpacePattern = regexp.MustCompile(`^[ -]*([a-z_]+):[^\s/:]`)

// readDocument returns the top node of the only YAML document in data, or nil
// if there is none to read. Problems may accompany a node.
func readDocument(data []byte) (*yaml.Node, source, []Problem) {
	if len(data) > maxFileSize {
		return nil, nil, []Problem{{Line: 1, Column: 1, Message: fmt.Sprintf(
			"the file is larger than %d KiB, the most womm accepts. Check that it is the right file, and move long commands into scripts", maxFileSize>>10)}}
	}

	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	if problem, found := findUnreadable(data); found {
		return nil, nil, []Problem{problem}
	}

	src := newSource(data)

	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, []Problem{syntaxProblem(src, err)}
	}

	var first, second yaml.Node

	err = loader.Load(&first)
	if errors.Is(err, io.EOF) {
		return nil, nil, []Problem{{Line: 1, Column: 1, Message: emptyMessage}}
	}

	if err != nil {
		return nil, nil, []Problem{syntaxProblem(src, err)}
	}

	root := first.Content[0]

	err = loader.Load(&second)
	if errors.Is(err, io.EOF) {
		return root, src, nil
	}

	if err != nil {
		return root, src, []Problem{syntaxProblem(src, err)}
	}

	problem := problemAt(&second, `a second YAML document starts here, and womm.yml may hold only one. Remove the "---" or "..." line, or everything after it`)
	if root.ShortTag() == typeNull {
		return nil, nil, []Problem{problem}
	}

	return root, src, []Problem{problem}
}

func problemAt(node *yaml.Node, format string, args ...any) Problem {
	return Problem{Line: node.Line, Column: node.Column, Message: fmt.Sprintf(format, args...)}
}

// syntaxProblem explains an error from the YAML library. It goes by the text
// the error points at, not the library's wording, which may change.
func syntaxProblem(src source, err error) Problem {
	var loadError *yaml.LoadError
	if !errors.As(err, &loadError) || loadError.Mark.Line == 0 {
		return Problem{Line: 1, Column: 1, Message: fmt.Sprintf("the file cannot be read as YAML: %v. Correct it and try again", err)}
	}

	at, start := loadError.Mark, loadError.ContextMark

	// The library puts the end of a file with no final line break on a line of
	// its own that does not exist.
	if at.Line > len(src) {
		at.Line, at.Column = len(src), len(src[len(src)-1])+1
	}

	if loadError.Stage == yaml.ParserStage {
		if opening := src.charAt(start.Line, start.Column); opening == '[' || opening == '{' {
			return Problem{at.Line, at.Column, fmt.Sprintf(
				`expected a comma or the end of the "%c" opened on line %d, column %d. Close it, or put a comma between its items`,
				opening, start.Line, start.Column)}
		}

		if first := src.firstSetting(); src.isOutdented(at.Line, first) {
			return Problem{at.Line, src.indent(at.Line) + 1, fmt.Sprintf(
				"this line is indented less than line %d, where the settings begin. Start every top-level setting in the same column", first)}
		}
	}

	before, _ := src.split(at.Line, at.Column)
	tabIndent := src.charAt(at.Line, at.Column) == '\t' && strings.TrimSpace(string(before)) == ""

	// The scanner's context is where the unreadable piece of text begins, but
	// for a tab that is the value before it, which may be lines away.
	if loadError.Stage == yaml.ScannerStage && start.Line > 0 && !tabIndent {
		at = start
		before, _ = src.split(at.Line, at.Column)
	}

	char := src.charAt(at.Line, at.Column)

	if char == ':' {
		if problem, found := missingSpace(src, at.Line); found {
			return problem
		}
	}

	message := syntaxMessage(char, loadError.Message)
	if closing := lastChar(before); char != ':' && strings.ContainsRune(`"']}`, closing) {
		message = fmt.Sprintf("there is more text after the closing %c, where the value ends. If it is all one value, put all of it in quotes", closing)
	}

	return Problem{max(at.Line, 1), max(at.Column, 1), message}
}

func lastChar(text []rune) rune {
	trimmed := strings.TrimSpace(string(text))
	if trimmed == "" {
		return 0
	}

	char, _ := utf8.DecodeLastRuneInString(trimmed)

	return char
}

// missingSpace explains a colon that is unexpected only because the setting
// before it has no space after its own colon. YAML joins the two lines.
func missingSpace(src source, line int) (Problem, bool) {
	for previous := line - 1; previous >= 1; previous-- {
		text := string(src[previous-1])
		if strings.TrimSpace(text) == "" {
			continue
		}

		match := missingSpacePattern.FindStringSubmatchIndex(text)
		if match == nil {
			return Problem{}, false
		}

		// The pattern matches only one-byte characters up to the name's end.
		return Problem{previous, match[3] + 1, fmt.Sprintf(
			"there is no space after this colon, so YAML does not read %q as a setting. Put a space after the colon", text[match[2]:match[3]])}, true
	}

	return Problem{}, false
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
		return fmt.Sprintf("this quoted text cannot be read: %s. Check that the quotes are closed, and use single quotes if the text contains a backslash", detail)
	case ':':
		return "this colon is not expected here. If it is part of a value, put all of the value in quotes. If it follows the name of a setting, check the indentation"
	default:
		return fmt.Sprintf("this is not valid YAML: %s. Check the indentation and punctuation here and on the line above, and put text that contains special characters in quotes", detail)
	}
}
