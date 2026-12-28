package setupcache

import (
	"fmt"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/pattern"
)

// choice applies the entries of setup.cache to the paths of the clean copy.
type choice struct {
	list    *pattern.List
	entries []*entry
	// leaveOut holds the files and links that setup did not make.
	leaveOut map[string]bool
	// leftOut lists those of them that the entries select.
	leftOut []string
}

// entry is one entry that includes something.
type entry struct {
	text string
	list *pattern.List
	// start is the path up to the first segment that is not a plain name. All that
	// the entry can match is there or below. It is empty if that may be anywhere.
	start   string
	matched bool
}

// choose reads the entries as the config holds them. leaveOut is every path in the
// clean copy that setup did not make: the tracked files and links, and the copy
// files.
func choose(entries, leaveOut []string) (*choice, error) {
	list, err := pattern.Compile(entries)
	if err != nil {
		return nil, err
	}

	c := &choice{list: list, leaveOut: make(map[string]bool, len(leaveOut))}
	for _, path := range leaveOut {
		c.leaveOut[path] = true
	}

	for _, text := range entries {
		if strings.HasPrefix(text, "!") {
			continue
		}

		alone, err := pattern.Compile([]string{text})
		if err != nil {
			return nil, err
		}

		c.entries = append(c.entries, &entry{text: text, list: alone, start: plainStart(text)})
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

// selects says whether a path belongs in the cache. A folder is asked about with a
// slash at its end, which stands for something in it that has no name yet. So
// "node_modules", "node_modules/" and "node_modules/**" all select the folder of
// that name, even when it is empty.
func (c *choice) selects(path string, isFolder bool) bool {
	asked := path
	if isFolder {
		asked += "/"
	}

	for _, entry := range c.entries {
		entry.matched = entry.matched || entry.list.Match(asked)
	}

	if !c.list.Match(asked) {
		return false
	}

	if !isFolder && c.leaveOut[path] {
		c.leftOut = append(c.leftOut, path)

		return false
	}

	return true
}

// reaches says whether an entry could select something in a folder. The answer may
// be yes when nothing there matches, and is never no when something does.
func (c *choice) reaches(folder string) bool {
	for _, entry := range c.entries {
		if entry.start == "" || strings.HasPrefix(entry.start+"/", folder+"/") || strings.HasPrefix(folder+"/", entry.start+"/") {
			return true
		}
	}

	return false
}

// whyNothing says why what was copied must not become a cache, or returns "". A
// cache that lacks what an entry names would later skip a setup that is needed.
func (c *choice) whyNothing(copied total) string {
	for _, entry := range c.entries {
		if !entry.matched {
			return fmt.Sprintf(`setup made nothing that matches %q in "cache", so womm saves no cache and setup runs every time. Correct that entry, or remove it if setup does not always make it`, entry.text)
		}
	}

	if copied.Files+copied.Links == 0 {
		return `"cache" selects no file that setup made, so womm saves no cache and setup runs every time. List the folders that setup creates, such as node_modules, or remove "cache"`
	}

	return ""
}
