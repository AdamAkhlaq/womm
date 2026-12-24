package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCheckTitleAccepts(t *testing.T) {
	t.Parallel()

	titles := []string{
		"feat: reuse passes after a squash merge",
		"feat!: rename the files setting",
		"feat(config)!: rename the files setting",
		"build(deps): bump github.com/goccy/go-yaml from 1.19.0 to 1.19.1",
		"ci(deps): bump golangci/golangci-lint-action from 10.0.0 to 10.0.1",
		"ci(deps): bump actions/checkout from `3d3c42e` to `d8cbb80`",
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

			if problems := checkTitle(title); len(problems) > 0 {
				t.Errorf("rejected: %q", problems)
			}
		})
	}
}

func TestCheckTitleRejects(t *testing.T) {
	t.Parallel()

	const (
		badShape  = "must look like"
		badType   = "not a known type"
		badScope  = "the scope must"
		noSummary = "summary is missing"
		spacing   = "exactly one space"
		lowercase = "start with a lowercase letter"
		endSpace  = "end with a space"
		fullStop  = "full stop"
	)

	tests := []struct {
		name  string
		title string
		want  []string
	}{
		{"empty", "", []string{"it is empty"}},
		{"no type", "add the thing", []string{badShape}},
		{"nothing before the colon", ": add the thing", []string{badShape}},
		{"unclosed scope", "feat(cli: add the thing", []string{badShape}},
		{"breaking mark before the scope", "feat!(cli): add the thing", []string{badShape}},
		{"second line", "feat: add the thing\nfix: another", []string{badShape}},
		{"unknown type", "feature: add the thing", []string{badType}},
		{"capitalised type", "Feat: add the thing", []string{badType}},
		{"leading space", " feat: add the thing", []string{badType}},
		{"empty scope", "feat(): add the thing", []string{badScope}},
		{"capitalised scope", "feat(CLI): add the thing", []string{badScope}},
		{"nothing after the colon", "feat:", []string{noSummary}},
		{"only a space after the colon", "feat: ", []string{noSummary}},
		{"no space after the colon", "feat:add the thing", []string{spacing}},
		{"two spaces after the colon", "feat:  add the thing", []string{spacing}},
		{"capitalised summary", "feat: Add the thing", []string{lowercase}},
		{"summary starts with a digit", "feat: 3 new things", []string{lowercase}},
		{"trailing space", "feat: add the thing ", []string{endSpace}},
		{"trailing full stop", "feat: add the thing.", []string{fullStop}},
		{"summary too long", "feat: " + strings.Repeat("a", 73), []string{"73 characters"}},
		{"three faults", "feature: Add the thing.", []string{badType, lowercase, fullStop}},
		{"bad type and no summary", "feature:", []string{badType, noSummary}},
		{
			"every fault at once",
			"Feature(CLI):A" + strings.Repeat("a", 72) + ". ",
			[]string{badType, badScope, spacing, endSpace, lowercase, fullStop, "74 characters"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := checkTitle(tt.title)
			if !slices.EqualFunc(got, tt.want, strings.Contains) {
				t.Errorf("problems %q, want one containing each of %q, in order", got, tt.want)
			}
		})
	}
}

func TestQuoteHidesWorkflowCommands(t *testing.T) {
	t.Parallel()

	for _, title := range []string{
		"feat: x ##[add-mask]the",
		"feat: x ####[add-mask]the",
		"##[add-mask]the: x",
		"::add-mask::the",
		"feat: x\n::add-mask::the",
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			got := quote(title)
			if strings.Contains(got, "##[") || strings.Contains(got, "\n") || strings.HasPrefix(got, "::") {
				t.Errorf("quote(%q) is %s, which holds a workflow command", title, got)
			}

			if back, err := strconv.Unquote(got); err != nil || back != title {
				t.Errorf("quote(%q) reads back as %q, error %v", title, back, err)
			}

			for _, problem := range checkTitle(title) {
				if strings.Contains(problem, "##[") {
					t.Errorf("problem %q holds a workflow command", problem)
				}
			}
		})
	}
}
