package setupcache

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/pattern"
)

// outcome is what became of one file, link or folder. The first three are also
// what the entries say of it beforehand.
type outcome int

const (
	copied outcome = iota
	notSelected
	projectOwned
	special
)

const noCache = ", so womm saves no cache and setup runs every time. "

// choice applies the entries of setup.cache to the paths of the clean copy.
type choice struct {
	list    *pattern.List
	entries []*entry
	// leaveOut holds the files and links that setup did not make.
	leaveOut map[string]bool
	// snapshot holds every folder above one of them. A restore must find those that
	// the cache uses, and never make one.
	snapshot map[string]bool

	// leftOut lists the files and links of leaveOut that the entries select, and
	// relied the folders of snapshot that were copied. The cache is complete only
	// together with both.
	leftOut, relied []string

	// replaced is a path of the project at which something else was copied.
	replaced string
}

type entry struct {
	text    string
	exclude bool
	list    *pattern.List
	// start is the path up to the first segment that is not a plain name. All that
	// the entry can match is there or below. It is empty if that may be anywhere.
	start string
	// matched is set when something that the entry matches was copied, or removed by
	// an exclusion. Until then, obstacle says why something was not.
	matched  bool
	obstacle string
}

// choose reads the entries as the config holds them. leaveOut is every path in the
// clean copy that setup did not make: the tracked files and links, and the copy
// files.
func choose(entries, leaveOut []string) (*choice, error) {
	list, err := pattern.Compile(entries)
	if err != nil {
		return nil, err
	}

	c := &choice{list: list, leaveOut: make(map[string]bool, len(leaveOut)), snapshot: map[string]bool{}}

	for _, path := range leaveOut {
		c.leaveOut[path] = true

		for i, char := range path {
			if char == '/' {
				c.snapshot[path[:i]] = true
			}
		}
	}

	for _, text := range entries {
		plain, exclude := strings.CutPrefix(text, "!")

		alone, err := pattern.Compile([]string{plain})
		if err != nil {
			return nil, err
		}

		c.entries = append(c.entries, &entry{text: text, exclude: exclude, list: alone, start: plainStart(plain)})
	}

	return c, nil
}

func plainStart(text string) string {
	segments := strings.Split(strings.TrimSuffix(text, "/"), "/")
	for i, segment := range segments {
		if strings.ContainsAny(segment, `*?[\`) {
			segments = segments[:i]

			break
		}
	}

	return strings.Join(segments, "/")
}

// asked is how the entries are asked about a path. The slash after a folder stands
// for something in it that has no name yet. So "node_modules", "node_modules/" and
// "node_modules/**" all select the folder of that name, even when it is empty.
func asked(path string, isFolder bool) string {
	if isFolder {
		return path + "/"
	}

	return path
}

func (c *choice) judge(path string, isFolder bool) outcome {
	switch {
	case c == nil:
		return copied
	case !c.list.Match(asked(path, isFolder)):
		return notSelected
	case !isFolder && c.leaveOut[path]:
		return projectOwned
	default:
		return copied
	}
}

// keeps says whether a selected folder is copied when nothing in it was. One of the
// snapshot is not, because the cache has nothing to add to it.
func (c *choice) keeps(folder string) bool {
	return c == nil || !c.snapshot[folder]
}

// account records what became of a path.
func (c *choice) account(path string, isFolder bool, result outcome) {
	if c == nil {
		return
	}

	switch {
	case result == projectOwned && !isFolder:
		c.leftOut = append(c.leftOut, path)
	case result == copied && (c.leaveOut[path] || c.snapshot[path] && !isFolder):
		// In a fresh copy, the project's own file or folder is in the way of this.
		c.replaced = path
	case result == copied && c.snapshot[path]:
		c.relied = append(c.relied, path)
	}

	for _, entry := range c.entries {
		if entry.matched || !entry.list.Match(asked(path, isFolder)) {
			continue
		}

		switch result {
		case projectOwned:
			entry.obstacle = fmt.Sprintf("%q belongs to the project and not to setup", shorten(path))
		case special:
			entry.obstacle = fmt.Sprintf("%q is a named pipe, a socket or a device", shorten(path))
		default:
			entry.matched = true
		}
	}
}

// reaches says whether an entry could select something in a folder. The answer may
// be yes when nothing there matches, and is never no when something does.
func (c *choice) reaches(folder string) bool {
	for _, entry := range slices.Backward(c.entries) {
		switch {
		case entry.exclude && entry.list.Match(asked(folder, true)):
			// This excludes everything in the folder, and no later entry reaches it.
			return false
		case entry.exclude:
		case entry.start == "" || strings.HasPrefix(entry.start+"/", folder+"/") || strings.HasPrefix(folder+"/", entry.start+"/"):
			return true
		}
	}

	return false
}

// lost returns one of the project's files that the entries select and that is not in the
// clean copy after setup, if there is one.
func (c *choice) lost(from *os.Root) string {
	for _, path := range slices.Sorted(maps.Keys(c.leaveOut)) {
		if !c.list.Match(path) {
			continue
		}

		info, err := from.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || err == nil && info.IsDir() {
			return path
		}
	}

	return ""
}

func whyLost(path string) string {
	return fmt.Sprintf("%q belongs to the project, and setup removed or replaced it"+noCache+"Make sure that setup leaves it in its place", shorten(path))
}

// whyRefused says why every restore would refuse what was copied, or returns "".
func (c *choice) whyRefused() string {
	if c.replaced != "" {
		return whyLost(c.replaced)
	}

	// The file was there before the copying, so this need not be the fault of setup.
	if path, differs := c.differs(inBytes(c.leftOut)); differs {
		return fmt.Sprintf("%q belongs to the project, and womm did not find it under exactly that path"+noCache+"Make sure that setup puts no link in the place of a folder above it, and that the project spells that folder the same everywhere, capitals included", shorten(path))
	}

	return ""
}

// whyNothing says why what was copied must not become a cache, or returns "". A
// cache that lacks what an entry names would later skip a setup that is needed.
func (c *choice) whyNothing(found total) string {
	for _, entry := range c.entries {
		switch {
		case entry.exclude || entry.matched:
		case entry.obstacle != "":
			return fmt.Sprintf(`nothing that matches %q in "cache" can be saved: %s`+noCache+`Remove that entry, or name what setup creates`, entry.text, entry.obstacle)
		default:
			return fmt.Sprintf(`nothing outside the excluded folders matches %q in "cache" after setup`+noCache+`Correct that entry, or remove it if setup does not always make it`, entry.text)
		}
	}

	switch {
	case found.Files+found.Links > 0:
		return ""
	case found.Folders > 0:
		return `"cache" selects folders with no file to save in them` + noCache + `List the folders that setup fills, such as node_modules, or remove "cache"`
	default:
		return `the "!" entries in "cache" exclude everything that the others select` + noCache + `Remove or narrow the ones that exclude too much`
	}
}
