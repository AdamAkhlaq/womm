package cigate

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const configFile = "womm.yml"

var (
	pinned = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

	// refusedKeys and eventTitle find what a new job may not hold.
	refusedKeys = regexp.MustCompile(`^(permissions|continue-on-error|shell|BASH_ENV|SHELLOPTS|BASH_FUNC_.*|GOFLAGS|GOENV|GOWORK|GORACE|GOROOT|HOME|XDG_CONFIG_HOME|PATH)$`)
	eventTitle  = regexp.MustCompile(`(?i)pull_request\s*(\.\s*title|\[\s*['"]title)|github_event_path|github\s*\.\s*event_path`)

	// free finds the paths of what may change without an edit in testdata.
	free = map[string]*regexp.Regexp{
		gateFile:   regexp.MustCompile(`^(name|jobs\.[^.]+\.(name|timeout-minutes)|jobs\.[^.]+\.steps\.\d+\.name)$`),
		configFile: regexp.MustCompile(`^(setup\.(timeout|files|cache)|checks\.\d+\.(timeout|needs|uses_git))$`),
	}
)

// missing stands for a value that is not there. A key without a value is nil.
type missing struct{}

func (missing) String() string { return "missing" }

func TestFilesAreHeld(t *testing.T) {
	t.Parallel()

	for _, problem := range checkFiles(t, readDocuments(t)) {
		t.Error(problem)
	}
}

func checkFiles(t *testing.T, documents map[string]map[string]any) []string {
	t.Helper()

	return slices.Concat(checkHeld(t, gateFile, documents[gateFile]), checkHeld(t, configFile, documents[configFile]), checkVersions(documents))
}

// TestEveryEditIsNoticed makes every small edit to the two real files, so no case
// has to be written for a new job, step or check.
func TestEveryEditIsNoticed(t *testing.T) {
	t.Parallel()

	allowed := []string{
		"with ci.yml: jobs.*", "ci.yml: name", "ci.yml: jobs.*.name", "ci.yml: jobs.*.timeout-minutes", "ci.yml: jobs.*.steps.*.name",
		"womm.yml: setup.timeout", "womm.yml: setup.files", "womm.yml: setup.cache", "womm.yml: checks.*.timeout", "womm.yml: checks.*.needs", "womm.yml: checks.*.uses_git",
	}
	job, place := regexp.MustCompile(`: jobs\.[^.]+`), regexp.MustCompile(`\.\d+`)
	documents := soundDocuments(t)

	for _, file := range []string{gateFile, configFile} {
		for _, edit := range edits("", documents[file]) {
			changed := maps.Clone(documents)
			changed[file], _ = edit.result.(map[string]any)

			path := place.ReplaceAllString(job.ReplaceAllString(file+": "+edit.path, ": jobs.*"), ".*")
			mayChange := slices.ContainsFunc(allowed, func(one string) bool {
				return path == one || edit.what+" "+path == one || strings.HasPrefix(path, one+".")
			})

			problems := checkFiles(t, changed)
			if noticed := len(problems) > 0; noticed == mayChange {
				t.Errorf("%s: %s %s: problems %q, want some: %t", file, edit.what, edit.path, problems, !mayChange)
			}

			for _, problem := range checkHeld(t, file, changed[file]) {
				if !strings.HasPrefix(problem, file+": ") || !strings.Contains(problem, " in internal/tools/cigate/testdata/"+file+" too") {
					t.Errorf("problem %q does not say where to change what", problem)
				}
			}
		}
	}
}

// soundDocuments returns the real files without new jobs, or ends the test if they
// have a problem already.
func soundDocuments(t *testing.T) map[string]map[string]any {
	t.Helper()

	documents := readDocuments(t)
	if len(checkFiles(t, documents)) > 0 {
		t.Fatal("the files have a problem already, which TestFilesAreHeld names: correct that first")
	}

	documents[gateFile], _ = withoutNewJobs(documents[gateFile], heldIn(t, gateFile))

	return documents
}

type edit struct {
	what, path string
	result     any
}

// edits returns a copy of a value for each small edit in it: something taken away,
// added, doubled or changed.
func edits(path string, value any) []edit {
	var found []edit

	inside := func(name string, item any, with func(any) any) {
		for _, one := range edits(path+name+".", item) {
			found = append(found, edit{one.what, one.path, with(one.result)})
		}
	}

	switch value := value.(type) {
	case map[string]any:
		with := func(key string, item any) any {
			changed := maps.Clone(value)
			changed[key] = item

			return changed
		}

		for key, item := range value {
			without := maps.Clone(value)
			delete(without, key)
			found = append(found, edit{"without", path + key, without})
			inside(key, item, func(changed any) any { return with(key, changed) })
		}

		for _, key := range []string{"name", "names", "if", "env", "Env", "id", "container", "continue-on-error", "advisory", "dir", "uses_git", "cache"} {
			if _, set := value[key]; !set {
				found = append(found, edit{"with", path + key, with(key, nil)})
			}
		}
	case []any:
		for i, item := range value {
			name := fmt.Sprint(i + 1)
			found = append(found,
				edit{"without", path + name, slices.Delete(slices.Clone(value), i, i+1)},
				edit{"twice", path + name, slices.Insert(slices.Clone(value), i, item)})
			inside(name, item, func(changed any) any {
				list := slices.Clone(value)
				list[i] = changed

				return list
			})
		}
	default:
		found = append(found, edit{"another", strings.TrimSuffix(path, "."), fmt.Sprint(value, "@more")})
	}

	return found
}

func checkHeld(t *testing.T, file string, found map[string]any) []string {
	t.Helper()

	want := heldIn(t, file)
	found, problems := withoutNewJobs(found, want)

	problems = append(problems, differences("", found, want, free[file])...)
	for i, problem := range problems {
		problems[i] = fmt.Sprintf("%s: %s. If you mean this change, make it in internal/tools/cigate/testdata/%s too, which holds what %s must contain, so that no check is weakened without a reviewer seeing it", file, problem, file, file)
	}

	return problems
}

func heldIn(t *testing.T, file string) map[string]any {
	t.Helper()

	return document(t, "internal", "tools", "cigate", "testdata", file)
}

// withoutNewJobs leaves out the jobs that are not in want, because a new one cannot
// make another one pass. The problems are about what it may not hold.
func withoutNewJobs(found, want map[string]any) (rest map[string]any, problems []string) {
	known, _ := want["jobs"].(map[string]any)
	jobs, _ := found["jobs"].(map[string]any)
	gate, _ := jobs[gateJob].(map[string]any)
	needs, _ := gate["needs"].([]any)

	isNew := func(name any) bool {
		key, _ := name.(string)

		return lookUp(known, key) == missing{}
	}

	if known == nil || gate == nil {
		return found, nil
	}

	rest, jobs, gate = maps.Clone(found), maps.Clone(jobs), maps.Clone(gate)
	gate["needs"] = slices.DeleteFunc(slices.Clone(needs), isNew)
	rest["jobs"], jobs[gateJob] = jobs, gate

	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		if !isNew(name) {
			continue
		}

		problems = append(problems, refusedIn("jobs."+name+".", jobs[name])...)
		delete(jobs, name)
	}

	return rest, problems
}

// refusedIn finds what a new job may not hold, because its failure might not count or
// it could do more than read.
func refusedIn(path string, value any) []string {
	var problems []string

	switch value := value.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			if refusedKeys.MatchString(key) {
				problems = append(problems, differences(path+key, value[key], missing{}, free[gateFile])...)
			} else {
				problems = append(problems, refusedIn(path+key+".", value[key])...)
			}
		}
	case []any:
		for i, item := range value {
			problems = append(problems, refusedIn(fmt.Sprintf("%s%d.", path, i+1), item)...)
		}
	case string:
		if eventTitle.MatchString(value) {
			problems = append(problems, strings.TrimSuffix(path, ".")+" reads the title of the pull request from the event, which is out of date when an old run is started again, want the one from the GitHub API")
		}
	}

	return problems
}

func TestNewJobIsFree(t *testing.T) {
	t.Parallel()

	documents := soundDocuments(t)
	jobs, _ := documents[gateFile]["jobs"].(map[string]any)
	gate, _ := jobs[gateJob].(map[string]any)
	needs, _ := gate["needs"].([]any)

	const name = "job-of-this-test"

	step := map[string]any{"run": "echo docs", "env": map[string]any{"PATHS": "1"}}
	jobs[name], gate["needs"] = map[string]any{"runs-on": "ubuntu-26.04", "steps": []any{step}}, append(needs, name)

	if problems := append(checkFiles(t, documents), checkGate(documents)...); len(problems) > 0 {
		t.Errorf("problems %q, want none", problems)
	}

	for _, key := range []string{
		"permissions", "continue-on-error", "shell", "BASH_ENV", "SHELLOPTS", "BASH_FUNC_go%%",
		"GOFLAGS", "GOENV", "GOWORK", "GORACE", "GOROOT", "HOME", "XDG_CONFIG_HOME", "PATH",
	} {
		step["env"] = map[string]any{key: nil}
		if problems := checkFiles(t, documents); len(problems) != 1 || !strings.Contains(problems[0], "jobs."+name+".steps.1.env."+key+" is") {
			t.Errorf("problems %q, want one about %s", problems, key)
		}
	}

	delete(step, "env")

	for _, title := range []string{"${{ github.event.pull_request.title }}", "${{ github.event.pull_request['title'] }}", "jq . $GITHUB_EVENT_PATH", "${{ github.event_path }}"} {
		step["run"] = title
		if problems := checkFiles(t, documents); len(problems) != 1 || !strings.Contains(problems[0], "reads the title") {
			t.Errorf("problems %q, want one about the title from %s", problems, title)
		}
	}
}

// differences says where two values differ, by paths such as jobs.lint.steps.1.uses.
// Of a list it gives only the first item that differs, because the later ones may
// only have moved.
func differences(path string, got, want any, free *regexp.Regexp) []string {
	switch want := want.(type) {
	case map[string]any:
		found, ok := got.(map[string]any)
		if !ok {
			break
		}

		both := maps.Clone(want)
		maps.Copy(both, found)

		var problems []string

		for _, key := range slices.Sorted(maps.Keys(both)) {
			if free.MatchString(path + key) {
				continue
			}

			a, b := lookUp(found, key), lookUp(want, key)
			if action, ok := a.(string); ok && key == "uses" {
				a, _, _ = strings.Cut(action, "@")
			}

			problems = append(problems, differences(path+key+".", a, b, free)...)
		}

		return problems
	case []any:
		found, ok := got.([]any)
		for i := range max(len(found), len(want)) {
			var a, b any = missing{}, missing{}
			if i < len(found) {
				a = found[i]
			}

			if i < len(want) {
				b = want[i]
			}

			if problems := differences(fmt.Sprintf("%s%d.", path, i+1), a, b, free); ok && len(problems) > 0 {
				return problems
			}
		}

		if ok {
			return nil
		}
	}

	if reflect.DeepEqual(got, want) {
		return nil
	}

	return []string{fmt.Sprintf("%s is %v, want %v", strings.TrimSuffix(path, "."), got, want)}
}

func lookUp(values map[string]any, key string) any {
	if value, set := values[key]; set {
		return value
	}

	return missing{}
}

func TestVersionsOfActions(t *testing.T) {
	t.Parallel()

	const digits = "0123456789abcdef0123456789abcdef01234567"

	for _, action := range []string{
		"someone/more@main", "someone/more@v1", "someone/more", "someone/more@refs/pull/9/head", "someone/more@" + digits[1:], "someone/more@" + digits + "0",
		"someone/more@" + strings.ToUpper(digits), "someone/more@" + strings.Repeat("g", 40), "more@" + digits, "docker://someone/more@" + digits, "./.github/actions/more",
		"actions/checkout@" + digits, "Actions/Checkout@" + digits,
	} {
		for _, job := range []map[string]any{{"uses": action}, {"steps": []any{map[string]any{"uses": action}}}} {
			documents := readDocuments(t)
			documents["more.yml"] = map[string]any{"jobs": map[string]any{"more": job}}

			if problems := checkVersions(documents); len(problems) != 1 || !strings.Contains(problems[0], "more.yml: the more job uses "+action) {
				t.Errorf("%s: problems %q, want one about it", action, problems)
			}
		}
	}

	// Dependabot changes a version everywhere at once.
	documents := map[string]map[string]any{}
	for _, file := range []string{"one.yml", "two.yml"} {
		documents[file] = map[string]any{"jobs": map[string]any{"more": map[string]any{"uses": "someone/more/part@" + digits}}}
	}

	if problems := checkVersions(documents); len(problems) > 0 {
		t.Errorf("problems %q, want none", problems)
	}
}

// checkVersions checks that every action is pinned to one commit, and to the same
// one wherever it is used.
func checkVersions(documents map[string]map[string]any) []string {
	var problems []string

	versions := map[string]string{}

	for _, file := range slices.Sorted(maps.Keys(documents)) {
		jobs, _ := documents[file]["jobs"].(map[string]any)

		for _, name := range slices.Sorted(maps.Keys(jobs)) {
			job, _ := jobs[name].(map[string]any)
			steps, _ := job["steps"].([]any)

			for _, item := range append([]any{job}, steps...) {
				current, _ := item.(map[string]any)

				action, set := current["uses"]
				if !set {
					continue
				}

				where := fmt.Sprintf("%s: the %s job uses %v", file, name, action)

				if !pinned.MatchString(fmt.Sprint(action)) {
					problems = append(problems, where+", which is not pinned to a full commit hash: write owner/action@ and the 40 digits of the commit. If it is a part of this repository or an image, put what it does into the job, because no test here looks into it")

					continue
				}

				// GitHub does not tell capitals from small letters in these names.
				key, version, _ := strings.Cut(strings.ToLower(fmt.Sprint(action)), "@")
				if known, found := versions[key]; found && known != version {
					problems = append(problems, fmt.Sprintf("%s, and an earlier job uses it at %s: use one version everywhere, so that a review of it holds for every job", where, known))
				} else {
					versions[key] = version
				}
			}
		}
	}

	return problems
}
