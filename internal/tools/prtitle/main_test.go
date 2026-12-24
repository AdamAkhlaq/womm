package main

import (
	"strings"
	"testing"
)

func TestCheckTitleAccepts(t *testing.T) {
	t.Parallel()

	titles := []string{
		"feat: reuse passes after a squash merge",
		"feat!: rename the files setting",
		"feat(config)!: rename the files setting",
		"build(deps): bump actions/checkout from 7.0.0 to 7.0.1",
		"chore(main): release 0.1.0",
		"fix: handle a title with: a second colon",
		"docs: " + strings.Repeat("a", 72),
		"docs(a-long-scope-does-not-count): " + strings.Repeat("a", 72),
		"docs: " + strings.Repeat("é", 72),
	}
	for _, kind := range types {
		titles = append(titles, kind+": change something")
	}

	for _, title := range titles {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if err := checkTitle(title); err != nil {
				t.Errorf("rejected: %v", err)
			}
		})
	}
}

func TestCheckTitleRejects(t *testing.T) {
	t.Parallel()

	const badShape = "must look like"

	tests := []struct {
		name   string
		title  string
		reason string
	}{
		{"empty", "", "empty"},
		{"no type", "add the thing", badShape},
		{"unknown type", "feature: add the thing", "not a known type"},
		{"capitalised type", "Feat: add the thing", "not a known type"},
		{"empty scope", "feat(): add the thing", badShape},
		{"capitalised scope", "feat(CLI): add the thing", badShape},
		{"unclosed scope", "feat(cli: add the thing", badShape},
		{"breaking mark before the scope", "feat!(cli): add the thing", badShape},
		{"no space after the colon", "feat:add the thing", badShape},
		{"no summary", "feat: ", badShape},
		{"leading space", " feat: add the thing", badShape},
		{"second line", "feat: add the thing\nfix: another", badShape},
		{"two spaces after the colon", "feat:  add the thing", "lowercase"},
		{"capitalised summary", "feat: Add the thing", "lowercase"},
		{"summary starts with a digit", "feat: 3 new things", "lowercase"},
		{"trailing space", "feat: add the thing ", "end with a space"},
		{"trailing full stop", "feat: add the thing.", "full stop"},
		{"summary too long", "feat: " + strings.Repeat("a", 73), "73 characters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := checkTitle(tt.title)
			if err == nil {
				t.Fatalf("accepted %q", tt.title)
			}

			if !strings.Contains(err.Error(), tt.reason) {
				t.Errorf("reason %q does not contain %q", err, tt.reason)
			}
		})
	}
}
