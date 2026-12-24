package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"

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
