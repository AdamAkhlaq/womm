package cigate

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// weakness is an edit to a real file that has to be noticed, with a part of the
// message about it.
type weakness struct {
	name, path string
	// value replaces what is at the path. See edited.
	value any
	want  string
}

type (
	// removed as a value takes out what is at the path.
	removed struct{}
	// added as a value goes into a list before what is at the path.
	added map[string]any
)

// checkEach makes each edit alone. The files are the real ones, so that this also
// shows that they are what find looks at.
func checkEach(t *testing.T, tests []weakness, file string, read func(*testing.T) map[string][]byte, find func(map[string][]byte) []string) {
	t.Helper()

	requireSound(t, file, read, find)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := read(t)
			files[file] = edited(t, files[file], map[string]any{tt.path: tt.value})

			if problems := find(files); len(problems) != 1 || !strings.Contains(problems[0], tt.want) {
				t.Errorf("problems %q, want one containing %q", problems, tt.want)
			}
		})
	}
}

// acceptEach makes each group of edits, which find must accept.
func acceptEach(t *testing.T, tests map[string]map[string]any, file string, read func(*testing.T) map[string][]byte, find func(map[string][]byte) []string) {
	t.Helper()

	requireSound(t, file, read, find)

	for name, edits := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := read(t)
			files[file] = edited(t, files[file], edits)

			if problems := find(files); len(problems) > 0 {
				t.Errorf("problems %q, want none", problems)
			}
		})
	}
}

// requireSound ends the test when the file has a problem without any edit, which
// would otherwise come up again in every case.
func requireSound(t *testing.T, file string, read func(*testing.T) map[string][]byte, find func(map[string][]byte) []string) {
	t.Helper()

	files := read(t)

	files[file] = edited(t, files[file], nil)
	if problems := find(files); len(problems) > 0 {
		t.Fatalf("%s has %d problems without any edit: correct them first", file, len(problems))
	}
}

// edited returns a YAML document with a new value at each path. The parts of a path
// are keys, places in a list counted from 0, or the names of its items. A place just
// after the last one adds to the list.
func edited(t *testing.T, content []byte, edits map[string]any) []byte {
	t.Helper()

	var document any
	if err := readDocument(content, &document); err != nil {
		t.Fatal(err)
	}

	for path, value := range edits {
		document = replaced(t, document, path, strings.Split(path, "."), value)
	}

	changed, err := yaml.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}

	return changed
}

func replaced(t *testing.T, node any, path string, parts []string, value any) any {
	t.Helper()

	if len(parts) == 0 {
		return value
	}

	key := parts[0]

	switch node := node.(type) {
	case map[string]any:
		if _, remove := value.(removed); remove && len(parts) == 1 {
			delete(node, key)

			return node
		}

		node[key] = replaced(t, node[key], path, parts[1:], value)

		return node
	case []any:
		place := slices.IndexFunc(node, func(item any) bool {
			fields, _ := item.(map[string]any)

			return fields["name"] == key
		})
		if number, err := strconv.Atoi(key); err == nil {
			place = number
		}

		_, remove := value.(removed)
		item, insert := value.(added)
		last := len(parts) == 1

		switch {
		case last && insert && place >= 0 && place <= len(node):
			return slices.Insert(node, place, any(map[string]any(item)))
		case last && !remove && place == len(node):
			return append(node, value)
		case place < 0 || place >= len(node):
		case last && remove:
			return slices.Delete(node, place, place+1)
		default:
			node[place] = replaced(t, node[place], path, parts[1:], value)

			return node
		}
	}

	t.Fatalf("the file has nothing at %s, at %q: correct the path in this test", path, key)

	return nil
}
