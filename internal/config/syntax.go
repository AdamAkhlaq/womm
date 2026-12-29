package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// missingSpacePattern finds a setting at the start of a line with no space
// after its colon. It leaves out addresses such as http://localhost.
var missingSpacePattern = regexp.MustCompile(`^[ -]*([a-z_]+):[^\s/:]`)

// bareNamePattern matches the text before a colon when it is only a name.
var bareNamePattern = regexp.MustCompile(`^[a-z_]+$`)

// syntaxFault is an error from the YAML library with the text around it.
type syntaxFault struct {
	src source
	// line and column are where the fault is, and char is the character there.
	line   int
	column int
	char   rune
	// before is the text to the left of the fault, without outer spaces.
	before string
	// context is the start of the list, group or value being read.
	context yaml.Mark
	stage   yaml.Stage
	detail  string
}

// syntaxProblem explains an error from the YAML library. It goes by the text
// the error points at, not the library's wording, which may change.
func syntaxProblem(src source, err error) Problem {
	var loadError *yaml.LoadError
	if !errors.As(err, &loadError) || loadError.Mark.Line == 0 {
		return Problem{Line: 1, Column: 1, Message: fmt.Sprintf("the file cannot be read as YAML: %v. Correct it and try again", err)}
	}

	fault := newSyntaxFault(src, loadError)

	// The most specific explanations come first.
	for _, explain := range []func(*syntaxFault) (Problem, bool){
		explainUnclosed,
		explainOutdent,
		explainMissingSpace,
		explainTextAfterClosing,
	} {
		if problem, found := explain(fault); found {
			return problem
		}
	}

	return explainCharacter(fault)
}

func newSyntaxFault(src source, err *yaml.LoadError) *syntaxFault {
	fault := &syntaxFault{src: src, context: err.ContextMark, stage: err.Stage, detail: err.Message}

	// The library puts the end of a file with no final line break on a line of
	// its own that does not exist.
	if err.Mark.Line > len(src) {
		return fault.at(len(src), len(src[len(src)-1])+1)
	}

	fault = fault.at(err.Mark.Line, err.Mark.Column)

	// The scanner's context is where the unreadable piece of text begins, but
	// for a tab that is the value before it, which may be lines away.
	isTabIndent := fault.char == '\t' && fault.before == ""
	if fault.stage == yaml.ScannerStage && fault.context.Line > 0 && !isTabIndent {
		fault = fault.at(fault.context.Line, fault.context.Column)
	}

	return fault
}

// at returns a copy of the fault moved to another position.
func (f *syntaxFault) at(line, column int) *syntaxFault {
	before, _ := f.src.split(line, column)

	moved := *f
	moved.line, moved.column = max(line, 1), max(column, 1)
	moved.char = f.src.charAt(line, column)
	moved.before = strings.TrimSpace(string(before))

	return &moved
}

func (f *syntaxFault) problem(format string, args ...any) Problem {
	return Problem{Line: f.line, Column: f.column, Message: fmt.Sprintf(format, args...)}
}

func explainUnclosed(f *syntaxFault) (Problem, bool) {
	opening := f.src.charAt(f.context.Line, f.context.Column)
	if f.stage != yaml.ParserStage || (opening != '[' && opening != '{') {
		return Problem{}, false
	}

	return f.problem(`expected a comma or the end of the "%c" opened on line %d, column %d. Close it, or put a comma between its items`,
		opening, f.context.Line, f.context.Column), true
}

func explainOutdent(f *syntaxFault) (Problem, bool) {
	first := f.src.firstSetting()
	if f.stage != yaml.ParserStage || !f.src.isOutdented(f.line, first) {
		return Problem{}, false
	}

	return f.at(f.line, f.src.indent(f.line)+1).problem(
		"this line is indented less than line %d, where the settings begin. Start every top-level setting in the same column", first), true
}

// explainMissingSpace finds a colon that is unexpected only because the setting
// before it has no space after its own colon. YAML joins the two lines.
func explainMissingSpace(f *syntaxFault) (Problem, bool) {
	if f.char != ':' || !bareNamePattern.MatchString(f.before) {
		return Problem{}, false
	}

	previous := f.line - 1
	for previous > 0 && strings.TrimSpace(string(f.src[previous-1])) == "" {
		previous--
	}

	if previous == 0 {
		return Problem{}, false
	}

	text := string(f.src[previous-1])

	match := missingSpacePattern.FindStringSubmatchIndex(text)
	if match == nil {
		return Problem{}, false
	}

	// The pattern matches only one-byte characters up to the name's end.
	return f.at(previous, match[3]+1).problem(
		"there is no space after this colon, so YAML does not read %s as a setting. Put a space after the colon", quote(text[match[2]:match[3]])), true
}

func explainTextAfterClosing(f *syntaxFault) (Problem, bool) {
	closing, _ := utf8.DecodeLastRuneInString(f.before)
	if f.char == ':' || !strings.ContainsRune(`"']}`, closing) {
		return Problem{}, false
	}

	if f.char == '#' {
		return f.problem(`a comment needs a space before the "#". Add one, or put all of the value in quotes if this is part of it`), true
	}

	return f.problem("there is more text after the closing %c, where the value ends. If it is all one value, put all of it in quotes", closing), true
}

func explainCharacter(f *syntaxFault) Problem {
	var message string

	switch f.char {
	case '!':
		message = tagMessage
	case '&':
		message = anchorMessage
	case '*':
		message = aliasMessage
	case '\t':
		message = "there is a tab here, and YAML does not allow tabs as indentation. Use spaces"
	case '>', '|':
		message = fmt.Sprintf(`this starts with "%c", which YAML reads as the start of a block of text. Put all of the value in quotes, as in ">=0.1.0"`, f.char)
	case '@', '`', '%':
		message = fmt.Sprintf(`a value cannot start with "%c" in YAML. Put all of the value in quotes`, f.char)
	case '"', '\'':
		message = fmt.Sprintf("this quoted text cannot be read: %s. Check that the quotes are closed, and use single quotes if the text contains a backslash", f.detail)
	case ':':
		message = "this colon is not expected here. If it is part of a value, put all of the value in quotes. If it follows the name of a setting, check the indentation"
	default:
		message = fmt.Sprintf("this is not valid YAML: %s. Check the indentation and punctuation here and on the line above, and put text that contains special characters in quotes", f.detail)
	}

	return Problem{Line: f.line, Column: f.column, Message: message}
}
