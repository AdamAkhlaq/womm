package snapshot

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// file is what a commit holds at a path. For a link the content is its target,
// and for a submodule the hash of a commit.
type file struct {
	mode, content string
}

const (
	ordinary      = "100644"
	runnable      = "100755"
	linkMode      = "120000"
	submoduleMode = "160000"
	// testDate is the date of every commit that does not have one of its own.
	testDate = 1767323045
)

// files is everything that a commit holds.
type files map[string]file

// change is what a commit does to the files of the one before.
type change func(files files)

func writes(name, content string) change {
	return func(files files) { files[name] = file{ordinary, content} }
}

func links(target, name string) change {
	return func(files files) { files[name] = file{linkMode, target} }
}

func executable(name string) change {
	return func(files files) { files[name] = file{runnable, files[name].content} }
}

func addSubmodule(digit string) change {
	return func(files files) { files["sub"] = file{submoduleMode, strings.Repeat(digit, 40)} }
}

// removes takes away a file or a folder.
func removes(name string) change {
	return func(files files) {
		maps.DeleteFunc(files, func(path string, _ file) bool { return path == name || strings.HasPrefix(path, name+"/") })
	}
}

// moves gives a file or a folder another name.
func moves(from, to string) change {
	return func(files files) {
		for path, moved := range maps.Clone(files) {
			if rest, found := strings.CutPrefix(path+"/", from+"/"); found {
				delete(files, path)
				files[strings.TrimSuffix(to+"/"+rest, "/")] = moved
			}
		}
	}
}

func all(changes ...change) change {
	return func(files files) {
		for _, one := range changes {
			one(files)
		}
	}
}

func nothing(files) {}

// within makes a change in a folder, as if that were the top folder.
func within(folder string, change change) change {
	return func(all files) {
		inside := files{}

		for path, file := range all {
			if rest, found := strings.CutPrefix(path, folder+"/"); found {
				inside[rest] = file

				delete(all, path)
			}
		}

		change(inside)

		for path, file := range inside {
			all[folder+"/"+path] = file
		}
	}
}

// history collects commits, and one start of git then makes them all. With git
// commit, each would take several.
type history struct {
	stream strings.Builder
	made   []files
}

// commit adds a commit that changes the files of its first parent, and returns
// the number by which later ones name it as a parent.
func (h *history) commit(change change, parents ...int) int {
	return h.commitAt(testDate, change, parents...)
}

func (h *history) commitAt(date int, change change, parents ...int) int {
	held := files{}
	if len(parents) > 0 {
		held = maps.Clone(h.made[parents[0]])
	}

	change(held)

	number := len(h.made)
	h.made = append(h.made, held)

	// Without this a commit that has no parent would get the one before.
	// The number in the message keeps commits apart that are the same otherwise.
	fmt.Fprintf(&h.stream, "reset refs/heads/%s\ncommit refs/heads/%[1]s\nmark :%d\ncommitter test <test@example.com> %d +0000\ndata 4\n%04[2]d\n", gittest.Branch, number+1, date)

	for i, parent := range parents {
		fmt.Fprintf(&h.stream, "%s :%d\n", map[bool]string{true: "from", false: "merge"}[i == 0], parent+1)
	}

	h.stream.WriteString("deleteall\n")

	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

	for path, file := range held {
		if file.mode == submoduleMode {
			fmt.Fprintf(&h.stream, "M %s %s \"%s\"\n", file.mode, file.content, quoted.Replace(path))
		} else {
			fmt.Fprintf(&h.stream, "M %s inline \"%s\"\ndata %d\n%s\n", file.mode, quoted.Replace(path), len(file.content), file.content)
		}
	}

	return number
}

// diverge adds a commit for each side of a merge, on top of a common start.
func (h *history) diverge(start int, onBase, onWork change) (commit, base int) {
	return h.commit(onWork, start), h.commit(onBase, start)
}

// makeIn makes the commits and the given branches in a repository, whose working
// files it leaves alone. It returns the hashes of the commits by their numbers.
// If main is not among the branches, it leads to the last commit.
func (h *history) makeIn(repo *gittest.Repo, branches map[string]int) []string {
	for name, number := range branches {
		fmt.Fprintf(&h.stream, "reset refs/heads/%s\nfrom :%d\n\n", name, number+1)
	}

	for number := range h.made {
		fmt.Fprintf(&h.stream, "get-mark :%d\n", number+1)
	}

	return strings.Fields(repo.GitInput([]byte(h.stream.String()), "fast-import", "--quiet", "--force"))
}

// tip returns the commit that a full reference or HEAD leads to. It reads git's
// own files where that is enough, which starts no git.
func tip(repo *gittest.Repo, name string) string {
	hash := "ref: " + name

	for range 2 {
		reference, isReference := strings.CutPrefix(hash, "ref: ")
		if !isReference {
			return hash
		}

		content, err := os.ReadFile(filepath.Join(repo.Dir(), ".git", reference)) //nolint:gosec // The file is in the test's own folder.
		if err != nil {
			break // It is packed, or this is a linked worktree.
		}

		hash = strings.TrimSpace(string(content))
	}

	if strings.HasPrefix(hash, "ref: ") {
		return repo.Git("rev-parse", "--verify", name)
	}

	return hash
}

// set adds a setting to a repository's own file, as git config --add does, and
// normally starts no git. It replaces the address of origin, of which there can be several.
func set(repo *gittest.Repo, name, value string) {
	if info, err := os.Lstat(filepath.Join(repo.Dir(), ".git")); err == nil && !info.IsDir() {
		repo.Git("config", "--add", name, value) // This is a linked worktree.

		return
	}

	setIn(filepath.Join(repo.Dir(), ".git", "config"), name, value)
}

// setGlobal is set for the file in the developer's home folder.
func setGlobal(repo *gittest.Repo, name, value string) {
	for _, variable := range repo.Environ() {
		if path, found := strings.CutPrefix(variable, "GIT_CONFIG_GLOBAL="); found {
			setIn(path, name, value)
		}
	}
}

func setIn(path, name, value string) {
	content, err := os.ReadFile(path) //nolint:gosec // The file is in the test's own folder.
	if err != nil {
		panic(err)
	}

	kept := string(content)
	if name == "remote.origin.url" {
		for line := range strings.Lines(kept) {
			if strings.HasPrefix(line, "\turl = ") {
				kept = strings.Replace(kept, line, "", 1)
			}
		}
	}

	section, rest, _ := strings.Cut(name, ".")
	last := strings.LastIndex(rest, ".")
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

	if last >= 0 {
		section += ` "` + quoted.Replace(rest[:last]) + `"`
	}

	must(os.WriteFile(path, fmt.Appendf(nil, "%s\n[%s]\n\t%s = \"%s\"\n", kept, section, rest[last+1:], quoted.Replace(value)), 0o600)) //nolint:gosec // The file is in the test's own folder.
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// Each of these stands in for a command of git in many tests, so what it does is
// compared with what git reads.
func TestHelpersThatStartNoGit(t *testing.T) {
	t.Parallel()

	repo, commit := committed(t)
	value := "a \"b\" \\ c;#\n\td "

	set(repo, "one.two", value)
	set(repo, "one.Sub \"x\".y\\z.Two", value)
	set(repo, "remote.origin.url", "first")
	set(repo, "remote.origin.url", "second")
	setGlobal(repo, "three.four", value)

	for name, want := range map[string]string{
		"one.two": value, "one.Sub \"x\".y\\z.two": value, "three.four": value, "remote.origin.url": "second",
	} {
		if got := repo.Git("config", "--get-all", name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}

	if got := tip(repo, "HEAD"); got != commit {
		t.Errorf("HEAD is at %s, want %s", got, commit)
	}

	repo.Git("pack-refs", "--all")

	if got := tip(repo, "refs/heads/"+gittest.Branch); got != commit {
		t.Errorf("the packed branch is at %s, want %s", got, commit)
	}
}
