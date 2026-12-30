package cleancopy

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/gittest"
	"github.com/AdamAkhlaq/womm/internal/snapshot"
)

var twoVersions = map[string]*model{"sha1": {name: "sha1", format: "sha1"}, "sha256": {name: "sha256", format: "sha256"}}

// inTwoVersions commits a few files twice, with a change in a folder.
func inTwoVersions(t *testing.T, format string) (repo *gittest.Repo, commit string) {
	t.Helper()

	made := twoVersions[format]
	repo = made.copied(t, func(repo *gittest.Repo) string {
		repo.Write("a", "one\n")
		repo.Write("src/deep/b", "two\n")
		repo.Write("src/deep/c", "old\n")
		must(t, os.Symlink("a", repo.Dir()+"/link"))
		repo.Commit("first")
		repo.Write("src/deep/c", "three\n")

		return repo.Commit("second")
	})

	return repo, made.commit
}

// objectFile is where the project stores an object.
func objectFile(repo *gittest.Repo, object string) string {
	name := repo.Git("rev-parse", object)

	return filepath.Join(repo.Dir(), ".git", "objects", name[:2], name[2:])
}

// Git checks nearly all of these out without a word.
func TestObjectWithOtherContent(t *testing.T) {
	t.Parallel()

	for format := range twoVersions {
		for name, test := range map[string]struct {
			object, other        string
			attributes, settings string
			want                 error
			says                 string
		}{
			"file":             {"HEAD:src/deep/b", "HEAD:a", "", "", ErrDamaged, `"src/deep/b"`},
			"filter":           {"HEAD:src/deep/b", "HEAD:a", "b filter=upper\n", "[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n", ErrDamaged, `"src/deep/b"`},
			"line endings":     {"HEAD:src/deep/b", "HEAD:a", "b text eol=crlf\n", "", ErrDamaged, `"src/deep/b"`},
			"encoding":         {"HEAD:src/deep/b", "HEAD:a", "b text working-tree-encoding=UTF-16LE\n", "", ErrDamaged, `"src/deep/b"`},
			"target of a link": {"HEAD:link", "HEAD:src/deep/b", "", "", ErrDamaged, `"link"`},
			"folder":           {"HEAD:src", "HEAD~1:src", "", "", ErrDamaged, `"src"`},
			"innermost folder": {"HEAD:src/deep", "HEAD~1:src/deep", "", "", ErrDamaged, `"src/deep"`},
			// Git compares these two itself.
			"top folder": {"HEAD^{tree}", "HEAD~1^{tree}", "", "", snapshot.ErrUnreadable, "hash mismatch"},
			"commit":     {"HEAD", "HEAD~1", "", "", snapshot.ErrUnreadable, "hash mismatch"},
		} {
			// Starting git is slow on some systems.
			if format == "sha256" && name != "file" && name != "folder" {
				continue
			}

			t.Run(format+" "+name, func(t *testing.T) {
				t.Parallel()

				repo, commit := inTwoVersions(t, format)
				configure(t, repo, test.settings)
				write(t, repo.Dir()+"/.git/info/attributes", test.attributes)

				source := sourceOf(t, repo)
				tested := exact(t, source, commit)

				object, other := objectFile(repo, test.object), objectFile(repo, test.other)
				must(t, os.Remove(object), os.Link(other, object))

				err := refused(t, source, tested, test.want)
				assertSays(t, err, test.says, "hash mismatch")

				if strings.Contains(err.Error(), "git itself may") {
					t.Errorf("error = %v, want no word about git", err)
				}
			})
		}
	}
}

// Git checks these out with the right bytes, but other commands of git in a check
// would show other ones.
func TestObjectWithWrongSize(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ attributes, object, content, says string }{
		"too small":  {"", "HEAD:src/deep/b", "blob 3\x00two\n", `"src/deep/b"`},
		"too large":  {"", "HEAD:src/deep/b", "blob 5\x00two\n", `"src/deep/b"`},
		"far beyond": {"b text eol=crlf\n", "HEAD:src/deep/b", "blob 99999999999\x00two\n", `"src/deep/b"`},
		// Git makes the right link of these two.
		"link too large": {"", "HEAD:link", "blob 2\x00a\x00", `"link"`},
		"link with more": {"", "HEAD:link", "blob 1\x00ab", `"link"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, commit := inTwoVersions(t, "sha1")
			write(t, repo.Dir()+"/.git/info/attributes", test.attributes)

			source := sourceOf(t, repo)
			tested := exact(t, source, commit)

			var packed bytes.Buffer

			writer := zlib.NewWriter(&packed)
			_, err := writer.Write([]byte(test.content))
			must(t, err, writer.Close())

			object := objectFile(repo, test.object)
			must(t, os.Remove(object))
			write(t, object, packed.String())

			assertSays(t, refused(t, source, tested, ErrDamaged), test.says, "hash mismatch")
		})
	}
}

// The list of files comes from womm's store, and the checkout goes by the project.
func TestStoreHidesFile(t *testing.T) {
	t.Parallel()

	repo, commit := inTwoVersions(t, "sha1")
	source := sourceOf(t, repo)
	tested := exact(t, source, commit)

	store, err := source.Storage.SnapshotsPath()
	must(t, err)

	folder := repo.Git("rev-parse", "HEAD:src/deep")
	other := repo.GitInput([]byte("100644 blob "+repo.Git("rev-parse", "HEAD:a")+"\tc\n"), "mktree")
	content, err := os.ReadFile(objectFile(repo, other))
	must(t, err)
	write(t, filepath.Join(store, "objects", folder[:2], folder[2:]), string(content))

	assertSays(t, refused(t, source, tested, ErrDamaged), `"src/deep/b", "src/deep/c": womm's own storage and the project disagree`)

	// These are only in the list.
	var entries []git.TreeEntry
	for _, path := range []string{"5", "3", "1", "2", "4"} {
		entries = append(entries, git.TreeEntry{Path: path})
	}

	err = confirmObjects(t.Context(), commit, source.Project, repo.Git("ls-tree", "-r", "-t", "-l", "-z", commit), entries)
	assertSays(t, err, `"1", "2", "3", "4", "5", "a", "link", "src/deep/b", "src/deep/c": womm's`)
}

func TestFilterThatChangesAnotherFile(t *testing.T) {
	t.Parallel()

	for filter, want := range map[string]string{
		"echo onf >a; echo longer >>src/deep/b; rm link; ln -s src/other link": `"a", "link", "src/deep/b": this is not`,
		"for i in ??; do echo x >$i; done":                                     `"09", and 2 more: this is not`,
	} {
		t.Run(filter, func(t *testing.T) {
			t.Parallel()

			repo := manyFiles.copied(t, func(repo *gittest.Repo) string {
				filled(t, repo)

				for i := range 12 {
					repo.Write(strconv.Itoa(i/10)+strconv.Itoa(i%10), "text\n")
				}

				repo.Write(".gitattributes", "z filter=changing\n")
				repo.Write("z", "last\n")

				return repo.Commit("filter")
			})
			configure(t, repo, "[filter \"changing\"]\n\tsmudge = \"{ "+filter+"; } >&2; cat\"\n")

			source := sourceOf(t, repo)
			assertSays(t, refused(t, source, exact(t, source, manyFiles.commit), ErrAltered), want)
		})
	}
}

// Something can still change the copy after womm has looked at each path.
func TestContentChangesLate(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	source := sourceOf(t, repo)
	entries, err := source.Store.Tree(t.Context(), plain.commit)
	must(t, err)

	made := created(t, source, plain.commit)
	aside := filepath.Join(gittest.TempDir(t), "aside")

	for path, change := range map[string]func(path string) error{
		"run.sh": func(path string) error { return os.WriteFile(path, []byte("exit\n"), 0o600) },
		"link":   func(path string) error { return os.Symlink("a", path) },
		// womm cannot read this one, which has another place in the list.
		"src/deep/b": func(string) error { return nil },
	} {
		must(t, os.Rename(filepath.Join(made.Path(), path), aside), change(filepath.Join(made.Path(), path)))

		// With this, git may convert any file, but never a link.
		carried := &conversion{values: map[string]string{"core.autocrlf": "true"}}
		given := map[string]attributes{"run.sh": {}, "src/deep/b": {}}
		before := &observation{disk: abilities{modes: true, links: true}}
		repository := source.Git.Bare(filepath.Join(made.Path(), ".git"))

		_, err := before.confirmContent(t.Context(), plain.commit, repository, topOf(t, made.Path()), entries, carried, given)
		if !errors.Is(err, ErrAltered) {
			t.Errorf("error = %v, want %v", err, ErrAltered)
		}

		assertSays(t, err, strconv.Quote(path))
		must(t, os.RemoveAll(filepath.Join(made.Path(), path)), os.Rename(aside, filepath.Join(made.Path(), path)))
	}
}

var manyFiles = model{name: "many"}

func TestWhatWasWritten(t *testing.T) {
	t.Parallel()

	repo, commit := convertible(t)
	useFilters(t, repo)

	made := created(t, sourceOf(t, repo), commit)
	paths := strings.Split(repo.Git("ls-tree", "-r", "--name-only", commit), "\n")

	// As long as this is open, no other folder can have its number.
	_, err := made.top.Stat(".")
	must(t, err)

	// HEAD is recorded too.
	if len(made.written) != len(paths)+1 {
		t.Errorf("%d paths are recorded, want %d", len(made.written), len(paths)+1)
	}

	link := state{mode: fs.ModeSymlink, hash: repo.Git("rev-parse", commit+":link"), size: int64(len("src/deep"))}
	if got := made.written["link"]; got != link {
		t.Errorf("the link is recorded as %v, want %v", got, link)
	}

	paths = slices.DeleteFunc(paths, func(path string) bool { return path == "link" })

	// Git gives a file on the disk the same name, if it is not to convert it.
	hashes := inCopy(t, made).GitInput([]byte(strings.Join(paths, "\n")), "hash-object", "--no-filters", "--stdin-paths")

	for i, want := range strings.Split(hashes, "\n") {
		info, err := os.Lstat(filepath.Join(made.Path(), paths[i]))
		must(t, err)

		if got := made.written[paths[i]]; got != (state{mode: info.Mode() & 0o100, hash: want, size: info.Size()}) {
			t.Errorf("%s is recorded as %v, want %s and %v", paths[i], got, want, info.Mode())
		}
	}
}

// Each file is named by the bytes that commands read, and not by those that git stores.
func TestWritten(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			repo, commit := committed(t, map[string]string{
				".gitattributes": "*.id ident\n*.crlf text eol=crlf\n*.upper filter=upper\n*.latin working-tree-encoding=ISO-8859-1\n",
				"plain":          "one\n", "a.id": "$Id$\n", "a.crlf": "one\ntwo\n", "a.upper": "one\n", "a.latin": "caf\u00e9\n",
			}, "--object-format="+format)
			configure(t, repo, "[filter \"upper\"]\n\tsmudge = tr a-z A-Z\n")

			nameOf := func(content string) string {
				return repo.GitInput([]byte(content), "hash-object", "-w", "--stdin")
			}

			repo.Git("read-tree", commit)
			repo.Git("update-index", "--add", "--cacheinfo", "120000,"+nameOf("a.id")+",link", "--cacheinfo", "160000,"+commit+",module")
			commit = repo.Git("commit-tree", "-p", commit, "-m", "more", repo.Git("write-tree"))

			made := created(t, sourceOf(t, repo), commit)

			// What commands change does not show.
			write(t, filepath.Join(made.Path(), "plain"), "changed\n")

			for path, content := range map[string]string{
				"plain": "one\n", "link": "a.id",
				"a.id": "$Id: " + nameOf("$Id$\n") + " $\n", "a.crlf": "one\r\ntwo\r\n", "a.upper": "ONE\n", "a.latin": "caf\xe9\n",
			} {
				kind := "file"
				if path == "link" {
					kind = "link"
				}

				assertWritten(t, made, path, kind, nameOf(content))

				converted := strings.HasPrefix(path, "a.")
				if stored := repo.Git("rev-parse", commit+":"+path); (stored != nameOf(content)) != converted {
					t.Errorf("git stores %s for %q, which is to be converted: %t", stored, path, converted)
				}
			}

			assertWritten(t, made, "module", "", "")

			for _, path := range []string{"", "other", "PLAIN", "./plain", "module/a", ".git", headFile} {
				assertNotWritten(t, made, path)
			}
		})
	}

	assertNotWritten(t, newCopy("/copy"), "plain")
}

// Git goes by a setting that is in no commit, and the hash alone does not show it.
func TestWrittenWithoutLinks(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	stored := repo.Git("rev-parse", plain.commit+":link")

	assertWritten(t, created(t, sourceOf(t, repo), plain.commit), "link", "link", stored)

	repo.Git("config", "--global", "core.symlinks", "false")

	made := created(t, sourceOf(t, repo), plain.commit)
	assertWritten(t, made, "link", "file", stored)
	assertWritten(t, made, "run.sh", "executable", repo.Git("rev-parse", plain.commit+":run.sh"))
}

// A stand-in for git says that the disk has no bit for programs, and a filter leaves
// files as such a disk would show them.
func TestWrittenWithoutModes(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	repo.Write(".gitattributes", "src/deep/b filter=changing\n")
	commit := repo.Commit("filter")
	repo.Git("config", "--global", "core.symlinks", "false")
	repo.Git("config", "--global", "filter.changing.smudge", "chmod a-x run.sh; chmod u+x a link; cat")

	program, err := exec.LookPath("git")
	must(t, err)

	folder := gittest.TempDir(t)
	writeProgram(t, folder+"/git", "#!/bin/sh\ncase \"$*\" in *--local*core.fileMode*) echo false; exit ;; esac\nexec '"+program+"' \"$@\"\n")

	made := created(t, sourceIn(t, repo, t.TempDir(), "PATH="+folder+":/usr/bin:/bin"), commit)

	for path, kind := range map[string]string{"run.sh": "file", "a": "executable", "link": "executable", "src/deep/b": "file"} {
		assertWritten(t, made, path, kind, repo.Git("rev-parse", commit+":"+path))
	}
}

// The setup fingerprint takes each kind that Create accepts for a mode of the commit,
// and refuses all others.
func TestKindsOfTheFingerprint(t *testing.T) {
	t.Parallel()

	id := strings.Repeat("1", 40)

	for _, mode := range []string{"100644", "100755", "120000", "160000"} {
		for _, found := range []fs.FileMode{0o600, 0o700, fs.ModeSymlink, fs.ModeDir} {
			accepted := false
			for _, disk := range []abilities{{}, {modes: true}, {links: true}, {modes: true, links: true}} {
				accepted = accepted || disk.match(mode, found)
			}

			file := fingerprint.File{Path: "a", Mode: mode, Hash: id, Kind: state{mode: found}.kind(), Written: id}
			if found.IsDir() {
				file.Written = ""
			}

			_, err := fingerprint.OfSetup(&fingerprint.SetupInput{
				Definition: fingerprint.SetupDefinition{Run: "make", Files: []string{"a"}},
				Files:      fingerprint.Files{file}, Machine: fingerprint.Machine{OS: "linux", Arch: "amd64"},
			})
			if (err == nil) != accepted {
				t.Errorf("%s as %v: Create accepts it: %t, and the fingerprint says %v", mode, found, accepted, err)
			}
		}
	}
}

func assertWritten(t *testing.T, made *Copy, path, wantKind, wantHash string) {
	t.Helper()

	if kind, name, known := made.Written(path); kind != wantKind || name != wantHash || !known {
		t.Errorf("Written(%q) = %q, %q, %t, want %q, %q", path, kind, name, known, wantKind, wantHash)
	}
}

func assertNotWritten(t *testing.T, made *Copy, path string) {
	t.Helper()

	if kind, name, known := made.Written(path); kind != "" || name != "" || known {
		t.Errorf("Written(%q) = %q, %q, %t, want nothing", path, kind, name, known)
	}
}

// Git itself says which files of text it writes with other line endings.
func TestWritesCRLF(t *testing.T) {
	t.Parallel()

	var (
		repo  = gittest.New(t)
		rules strings.Builder
		names []string
	)

	for _, text := range []string{"", " text", " -text", " text=auto", " text=input", " text=other", " crlf", " -crlf", " crlf=input", " crlf=other", " text=other crlf", " text=true -crlf", " text=other crlf=input", " text=other crlf=auto"} {
		for _, eol := range []string{"", " eol=lf", " eol=crlf", " -eol", " eol=other"} {
			name := strconv.Itoa(len(names))
			names = append(names, name)
			rules.WriteString(name + text + eol + "\n")
		}
	}

	write(t, repo.Dir()+"/.git/info/attributes", rules.String())

	object := repo.GitInput([]byte("one\ntwo\n"), "hash-object", "-w", "--stdin")
	// Git may leave these line endings alone.
	mixed := repo.GitInput([]byte("one\r\ntwo\n"), "hash-object", "-w", "--stdin")
	source := sourceOf(t, repo)

	var (
		entries []git.TreeEntry
		wanted  strings.Builder
	)

	for _, name := range names {
		entries = append(entries, git.TreeEntry{Mode: "100644", Path: name})
		wanted.WriteString(object + " " + name + "\n" + mixed + " " + name + "\n")
	}

	given, err := attributesOf(t.Context(), source.Project, entries)
	must(t, err)

	for _, autocrlf := range []string{"", "false", "True", "INPUT", "0", "off"} {
		for _, eol := range []string{"", "lf", "CRLF", "native"} {
			settings := &conversion{values: map[string]string{"core.autocrlf": autocrlf, "core.eol": eol}}

			command := exec.CommandContext(t.Context(), "git", "-c", "core.autocrlf="+autocrlf, "-c", "core.eol="+eol, "cat-file", "--batch=", "--filters") //nolint:gosec // The arguments are above.
			command.Dir, command.Env, command.Stdin = repo.Dir(), repo.Environ(), strings.NewReader(wanted.String())

			output, err := command.Output()
			must(t, err)

			// Each file comes with an empty line before it and after it.
			for i, content := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n\n") {
				applied := given[names[i/2]]

				got, want := settings.writesCRLF(&applied), strings.HasSuffix(content, "\r")
				if i%2 == 1 {
					got = got && !isAuto(&applied)
				}

				if got != want {
					t.Errorf("autocrlf %q, eol %q, attributes %+v, content %q: womm expects CRLF: %v, want %v", autocrlf, eol, applied, content, got, want)
				}
			}
		}
	}
}

func newHash(int) hash.Hash { return hashFor("") }

// actingHash does something before womm reads the first byte of a file.
type actingHash struct {
	hash.Hash
	act func()
}

func (h *actingHash) Write(content []byte) (int, error) {
	if h.act != nil {
		h.act()
		h.act = nil
	}

	return h.Hash.Write(content)
}

// growingHash does something before womm reads each part of a file.
type growingHash struct {
	hash.Hash
	act func()
}

func (h *growingHash) Write(content []byte) (int, error) {
	h.act()

	return h.Hash.Write(content)
}

func TestFileChangesWhileItIsRead(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	path := filepath.Join(folder, "file")
	top := topOf(t, folder)
	cause := errors.New("interrupted by the test")
	ctx, cancel := context.WithCancelCause(t.Context())

	for name, test := range map[string]struct {
		act  func()
		want error
	}{
		"grows":   {func() { write(t, path, "longer content") }, errReplaced},
		"shrinks": {func() { must(t, os.Truncate(path, 1)) }, errReplaced},
		"stays":   {nil, nil},
	} {
		write(t, path, "content")

		_, err := readFile(ctx, top, "file", &actingHash{hashFor(""), test.act}, make([]byte, len("content")))
		if !errors.Is(err, test.want) {
			t.Errorf("%s: error = %v, want %v", name, err, test.want)
		}
	}

	// This one grows as fast as womm reads it.
	written := 0
	growing := &growingHash{hashFor(""), func() {
		written++
		if written < 100 {
			write(t, path, strings.Repeat("content", written+1))
		}
	}}

	if _, err := readFile(ctx, top, "file", growing, make([]byte, len("content"))); !errors.Is(err, errReplaced) || written > 5 {
		t.Errorf("error = %v after %d reads, want %v at once", err, written, errReplaced)
	}

	_, err := readFile(ctx, top, "file", &actingHash{hashFor(""), func() { cancel(cause) }}, make([]byte, len("content")))
	if !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}

	if _, err = readFiles(ctx, top, []git.TreeEntry{{Path: "file"}}, newHash, func(_ int, err error) error { return err }); !errors.Is(err, cause) {
		t.Errorf("error = %v, want the cause", err)
	}
}

func TestCannotReadFile(t *testing.T) {
	t.Parallel()

	folder := gittest.TempDir(t)
	pipe(t, folder+"/pipe")

	for path, want := range map[string]error{"pipe": errNotRegular, "missing": fs.ErrNotExist} {
		_, err := readFiles(t.Context(), topOf(t, folder), []git.TreeEntry{{Path: path}}, newHash, func(_ int, err error) error { return cannotRead(path, err) })
		if !errors.Is(err, want) || !errors.Is(err, ErrAltered) {
			t.Errorf("%s: error = %v, want %v and %v", path, err, want, ErrAltered)
		}
	}

	// This has the number of the file that womm saw, as if the disk had used the
	// number again. Nothing writes to it, so it would look like an empty file.
	top := topOf(t, folder)
	seen, err := top.Lstat("pipe")
	must(t, err)

	if now, err := readContent(t.Context(), top.OpenFile, "pipe", seen, hashFor(""), make([]byte, 1)); !errors.Is(err, errNotRegular) || now.mode != fs.ModeNamedPipe {
		t.Errorf("readContent = %v, %v, want a pipe and %v", now, err, errNotRegular)
	}

	// These say nothing about the copy.
	for _, own := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EIO} {
		err := cannotRead("file", &fs.PathError{Op: "open", Path: "file", Err: own})
		if !errors.Is(err, own) || errors.Is(err, ErrAltered) {
			t.Errorf("error = %v, want %v alone", err, own)
		}

		assertSays(t, err, `"file"`, "ry again", "ulimit -n")
	}

	if err := cannotRead("file", syscall.EACCES); !errors.Is(err, ErrAltered) {
		t.Errorf("error = %v, want %v", err, ErrAltered)
	}

	// This can be opened, and reading its first byte is such a failure.
	if _, err := os.Lstat("/proc/self/mem"); err == nil {
		_, err = readFiles(t.Context(), topOf(t, "/proc/self"), []git.TreeEntry{{Path: "mem"}}, newHash, func(_ int, err error) error { return cannotRead("mem", err) })
		if !errors.Is(err, syscall.EIO) || errors.Is(err, ErrAltered) {
			t.Errorf("error = %v, want %v alone", err, syscall.EIO)
		}
	}
}

// womm runs git again to look for the object, and that would hide the first error.
func TestStopWhileObjectsAreCompared(t *testing.T) {
	t.Parallel()

	for _, first := range []error{git.ErrStillRunning, errors.Join(git.ErrStopped, git.ErrStillRunning), fmt.Errorf("%w %w", git.ErrStillRunning, &git.CommandError{ExitCode: 1})} {
		calls := 0

		err := findDamaged([]object{{"a", "a"}, {"b", "b"}}, func([]object) error {
			calls++
			if calls == 1 {
				return first
			}

			return git.ErrStopped
		})
		if !errors.Is(err, first) || calls != 1 {
			t.Errorf("findDamaged = %v after %d calls, want %v at once", err, calls, first)
		}

		// The same while it looks for the object.
		calls = 0

		err = findDamaged([]object{{"a", "a"}, {"b", "b"}}, func([]object) error {
			calls++
			if calls == 1 {
				return &git.CommandError{ExitCode: 128}
			}

			return first
		})
		if !errors.Is(err, first) || errors.Is(err, ErrDamaged) || calls != 2 {
			t.Errorf("findDamaged = %v after %d calls, want %v after 2", err, calls, first)
		}
	}
}

func TestSubmoduleInCommit(t *testing.T) {
	t.Parallel()

	repo := sample(t)
	// Its commit is stored in another repository.
	repo.Git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", len(plain.commit))+",module")
	repo.Git("commit", "--quiet", "--message", "submodule")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))
	assertHolds(t, made.Path()+"/module")

	if got := made.written["module"]; got != (state{mode: fs.ModeDir}) {
		t.Errorf("the submodule is recorded as %v, want a folder", got)
	}
}

// Git leaves these files as they are stored, so nothing else may change them.
func TestAttributesThatConvertNothing(t *testing.T) {
	t.Parallel()

	repo, _ := inTwoVersions(t, "sha1")
	repo.Write("z", "last\n")
	head := repo.Commit("z")
	configure(t, repo, "[filter \"changing\"]\n\tsmudge = \"{ for i in a src/deep/b src/deep/c; do echo x >$i; done; } >&2; cat\"\n"+
		"[filter \"empty\"]\n\tsmudge =\n[filter \"unspecified\"]\n\tsmudge = tr a-z A-Z\n")
	write(t, repo.Dir()+"/.git/info/attributes", "z filter=changing\na working-tree-encoding=Utf8\nb working-tree-encoding=utf-8\nc filter=empty\n")

	source := sourceOf(t, repo)
	assertSays(t, refused(t, source, exact(t, source, head), ErrAltered), `"a", "src/deep/b", "src/deep/c": this is not`)
}

// Git then writes .gitattributes itself in that encoding.
func TestEverythingHasAnEncoding(t *testing.T) {
	t.Parallel()

	repo, _ := inTwoVersions(t, "sha1")
	rule := repo.GitInput([]byte("* working-tree-encoding=UTF-16LE\n"), "hash-object", "-w", "--stdin")
	repo.Git("update-index", "--add", "--cacheinfo", "100644,"+rule+",.gitattributes")
	repo.Git("commit", "--quiet", "--message", "encoding")

	made := created(t, sourceOf(t, repo), repo.Git("rev-parse", "HEAD"))

	content, err := os.ReadFile(made.Path() + "/a")
	must(t, err)

	if want := "o\x00n\x00e\x00\n\x00"; string(content) != want {
		t.Errorf("the file holds %q, want %q", content, want)
	}

	content, err = os.ReadFile(made.Path() + "/.gitattributes")
	must(t, err)

	if !strings.HasPrefix(string(content), "*\x00 \x00") {
		t.Errorf("the rules are %q, which git did not convert, so this proves little", content)
	}
}

// writeProgram writes a program that the test runs. A process that another test
// forks meanwhile would hold the file open for writing, and then Linux refuses to
// run it.
func writeProgram(t *testing.T, path, content string) {
	t.Helper()

	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	write(t, path, content)
	must(t, chmod(path, 0o700))
}

func TestOnlyGivenObjectsAreCompared(t *testing.T) {
	t.Parallel()

	repo, commit := inTwoVersions(t, "sha1")
	repo.Git("commit-graph", "write", "--reachable")

	source := sourceOf(t, repo)
	entries, err := source.read(t.Context(), exact(t, source, commit))
	must(t, err)

	stored := repo.Git("ls-tree", "-r", "-t", "-l", "-z", commit)
	file, parent, tested := objectFile(repo, commit+":a"), objectFile(repo, commit+"~1"), objectFile(repo, commit)

	// An older commit is not looked for.
	kept, err := os.ReadFile(objectFile(repo, commit+"~1"))
	must(t, err, os.Remove(parent), confirmObjects(t.Context(), commit, source.Project, stored, entries))

	// The commit is not blamed for a file.
	must(t, os.Remove(file))
	assertSays(t, confirmObjects(t.Context(), commit, source.Project, stored, entries), `"a", object `)

	// Git reads the commit, although the graph has its parts as well.
	must(t, os.Remove(tested))
	write(t, tested, string(kept))
	assertSays(t, confirmObjects(t.Context(), commit, source.Project, stored, entries), "the commit itself", "hash mismatch")
}

// Git can fail for a reason that has nothing to do with an object.
func TestObjectsCannotBeCompared(t *testing.T) {
	t.Parallel()

	repo := sample(t)

	program, err := exec.LookPath("git")
	must(t, err)

	folder := gittest.TempDir(t)
	path := "PATH=" + folder + ":/usr/bin:/bin"

	for name, action := range map[string]string{
		"once":      "[ -e '" + folder + "/failed' ] || { : >'" + folder + "/failed'; echo the reason >&2; exit 128; }",
		"always":    "echo the reason >&2; exit 128",
		"is killed": "kill -9 $$",
	} {
		writeProgram(t, folder+"/git", "#!/bin/sh\ncase \"$*\" in *--verify-objects*) "+action+" ;; esac\nexec '"+program+"' \"$@\"\n")

		source := sourceIn(t, repo, t.TempDir(), path)

		tested := exact(t, source, plain.commit)

		switch name {
		case "is killed":
			assertSays(t, refused(t, source, tested, ErrCrashed), "a newer one may work")
		case "always":
			assertSays(t, refused(t, source, tested, ErrDamaged), "the commit itself", "git itself may be what fails", "the reason")
		default:
			assertSays(t, refused(t, source, tested, ErrCheckout), "the reason")
		}
	}

	// Stopping git says nothing about an object either.
	stop := make(chan struct{})
	source := sourceWith(t, repo, t.TempDir(), repo.Environ(), git.StopNow(stop))

	close(stop)

	if err := confirmObjects(t.Context(), plain.commit, source.Project, "", nil); !errors.Is(err, git.ErrStopped) {
		t.Errorf("confirmObjects = %v, want %v", err, git.ErrStopped)
	}

	if _, err := attributesOf(t.Context(), source.Project, []git.TreeEntry{{Mode: "100644", Path: "a"}}); !errors.Is(err, git.ErrStopped) {
		t.Errorf("attributesOf = %v, want %v", err, git.ErrStopped)
	}
}
