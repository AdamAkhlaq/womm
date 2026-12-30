package setupcache

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Setup put something else at a path of the project that no entry selects.
func TestPlaceOfTheProjectIsTaken(t *testing.T) {
	t.Parallel()

	const taken = " belongs to the project, and setup removed or replaced it"

	for name, test := range map[string]struct {
		entries []string
		take    func(from string) error
		why     string
	}{
		"file, by a folder":          {[]string{"cfg/"}, toFolder("cfg"), `"cfg"` + taken},
		"file, by what is in it":     {[]string{"cfg/*"}, toFolder("cfg"), `"cfg"` + taken},
		"file, by all that is in it": {[]string{"cfg/**"}, toFolder("cfg"), `"cfg"` + taken},
		"file, by an empty folder": {[]string{"cfg/"}, func(from string) error {
			return errors.Join(os.Remove(from+"/cfg"), os.Mkdir(from+"/cfg", 0o700))
		}, `"cfg"` + taken},
		"link, by a folder": {[]string{"**/node_modules/"}, toFolder("node_modules"), `"node_modules"` + taken},
		"folder, by a file": {[]string{"vendor", "!vendor/own"}, func(from string) error {
			return errors.Join(os.RemoveAll(from+"/vendor"), os.WriteFile(from+"/vendor", nil, 0o600))
		}, `"vendor"` + taken},
		"folder, by a link that is not selected": {[]string{"vendor/*", "made"}, func(from string) error {
			return errors.Join(os.Rename(from+"/vendor", from+"/moved"), os.Symlink("moved", from+"/vendor"))
		}, `"vendor/own" belongs to the project, and womm did not find it under exactly that path, so womm saves no cache and setup runs every time. Make sure that setup puts no link in the place of a folder above it, and that the project spells that folder the same everywhere, capitals included`},
		"nothing that is selected": {[]string{"made", "vendor/"}, toFolder("cfg"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, p := caching(t)
			must(t, os.RemoveAll(p.from+"/node_modules"), os.Symlink("src", p.from+"/node_modules"))
			write(t, p.from+"/cfg", p.from+"/vendor/own", p.from+"/vendor/made", p.from+"/made")
			c.LeaveOut = append(c.LeaveOut, "cfg", "node_modules", "vendor/own")
			c.Entries = test.entries
			must(t, test.take(p.from))

			saved, err := c.Save(t.Context())
			must(t, err)

			if saved.Why == "" != (test.why == "") || !strings.Contains(saved.Why, test.why) {
				t.Errorf("why = %q, want %q", saved.Why, test.why)
			}

			if test.why != "" {
				if !strings.Contains(saved.Why, "so womm saves no cache and setup runs every time. Make sure that setup") {
					t.Errorf("why = %q, want what follows and what to do", saved.Why)
				}

				assertKeys(t, p.to)
			}
		})
	}
}

// The advice is there for one path at a time, and this is the one that was found last.
func TestTwoPlacesOfTheProjectAreTaken(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	write(t, p.from+"/cfg", p.from+"/etc", p.from+"/made")
	c.LeaveOut = append(c.LeaveOut, "cfg/own", "etc/own")
	c.Entries = []string{"cfg", "etc", "made", "!*/own"}

	c.transfer = func(chosen *choice) *transfer {
		t := newTransfer(chosen)
		list := t.readNames
		t.readNames = func(folder *os.File) ([]string, error) {
			names, err := list(folder)
			slices.Sort(names)

			return names, err
		}

		return t
	}

	saved, err := c.Save(t.Context())
	if err != nil || !strings.HasPrefix(saved.Why, `"etc" belongs to the project`) {
		t.Errorf("Save = %+v, %v, want that etc was replaced", saved, err)
	}
}

func TestLongPathOfTheProjectIsShortened(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	long := strings.Repeat("a", 200)
	write(t, p.from+"/vendor/"+long, p.from+"/made")
	c.LeaveOut = append(c.LeaveOut, "vendor/"+long)
	c.Entries = []string{"vendor/*", "made"}
	must(t, os.Rename(p.from+"/vendor", p.from+"/moved"), os.Symlink("moved", p.from+"/vendor"))

	saved, err := c.Save(t.Context())
	if err != nil || !strings.HasPrefix(saved.Why, `"vendor/aaa`) || !strings.Contains(saved.Why, "aaa...aaa") || !strings.Contains(saved.Why, "under exactly that path") {
		t.Errorf("Save = %+v, %v, want a shortened path", saved, err)
	}
}

// toFolder puts a folder with a file in the place of something else.
func toFolder(path string) func(from string) error {
	return func(from string) error {
		return errors.Join(os.Remove(from+"/"+path), os.Mkdir(from+"/"+path, 0o700), os.WriteFile(from+"/"+path+"/file", nil, 0o600))
	}
}

// change makes, replaces or removes something at a random path.
func change(random *rand.Rand, top string, removes bool) {
	path := top
	for range 1 + random.IntN(3) {
		path += "/" + []string{"a", "b", "c"}[random.IntN(3)]
	}

	if removes && random.IntN(2) == 0 {
		_ = os.RemoveAll(path)
	}

	// Nothing is made below a link, or where a file is in the way.
	above, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err == nil && above != filepath.Dir(path) || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}

	switch random.IntN(6) {
	case 0:
		_ = os.Mkdir(path, 0o700)
	case 1:
		_ = os.Symlink([]string{"a", "../b", "nowhere"}[random.IntN(3)], path)
	default:
		if _, err := os.Lstat(path); err != nil {
			_ = os.WriteFile(path, []byte(path[len(top):]), 0o600)
		}
	}
}

// What Save keeps, a restore into a fresh copy of the same project accepts, and Save says
// that setup changed something only when it did.
func TestNoSaveIsUseless(t *testing.T) {
	t.Parallel()

	const projects = 60

	blames := regexp.MustCompile(`^"([^"]*)" belongs to the project, and `)
	random := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // The same projects every time.
	accepted, blamed := 0, 0

	for range projects {
		c, p := caching(t)
		must(t, os.RemoveAll(p.from), os.Mkdir(p.from, 0o700))

		for range random.IntN(6) {
			change(random, p.from, false)
		}

		fresh := p.outside + "/fresh"
		must(t, newTransfer(nil).run(t.Context(), p.from, mkdir(t, fresh)))

		c.LeaveOut = slices.DeleteFunc(names(t, p.from), func(name string) bool { return strings.HasSuffix(name, "/") })
		removeEmpty(fresh)
		removeEmpty(p.from)

		for range 1 + random.IntN(8) {
			change(random, p.from, true)
		}

		c.Entries = nil
		for range 1 + random.IntN(3) {
			c.Entries = append(c.Entries, someEntries[random.IntN(len(someEntries))])
		}

		setup := names(t, p.from)

		saved, err := c.Save(t.Context())
		must(t, err, saved.Left)

		if name := blames.FindStringSubmatch(saved.Why); name != nil {
			blamed++

			if isSame(fresh, p.from, name[1]) {
				t.Errorf("%q with %q is blamed on setup, which left it alone: %q", c.LeaveOut, setup, saved.Why)
			}
		}

		if saved.Why != "" {
			continue
		}

		must(t, os.Rename(p.from, p.outside+"/used"), os.Rename(fresh, p.from))

		restored, err := c.Restore(t.Context())
		if err != nil || restored.Why != "" {
			t.Errorf("%q of %q, with the project's %q, was saved and refused: %+v, %v", c.Entries, setup, c.LeaveOut, restored, err)
		}

		accepted++
	}

	t.Logf("of %d projects, %d were saved and %d blamed on setup", projects, accepted, blamed)

	if accepted < 10 || blamed < 5 {
		t.Error("too few projects show anything")
	}
}

func mkdir(t *testing.T, path string) string {
	t.Helper()

	must(t, os.Mkdir(path, 0o700))

	return path
}

// removeEmpty removes the folders that git would not make.
func removeEmpty(folder string) {
	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		if entry.IsDir() {
			removeEmpty(folder + "/" + entry.Name())
			_ = os.Remove(folder + "/" + entry.Name())
		}
	}
}

// isSame says whether a path, and each folder above it, is the same kind of thing in two
// copies.
func isSame(one, two, path string) bool {
	kind := func(path string) fs.FileMode {
		info, err := os.Lstat(path)
		if err != nil {
			return fs.ModeIrregular
		}

		return info.Mode().Type()
	}

	for ; path != "."; path = filepath.Dir(path) {
		if kind(one+"/"+path) != kind(two+"/"+path) {
			return false
		}
	}

	return true
}
