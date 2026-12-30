package cleancopy

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"hash"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// isUndone says whether womm undoes what git may do to the file.
func (c *conversion) isUndone(given *attributes) bool {
	return !c.isOpaque(given) && (given.ident == "set" || c.writesCRLF(given))
}

// undoing names a file on the disk as it is. It also finds out whether git would
// write this file for what it stores under a name.
type undoing struct {
	hash.Hash
	name  string
	begun bool
	ways  []*way
	right bool
}

// undoing starts one for a file with this name and size in the commit.
func (c *conversion) undoing(commit, name, size string, given *attributes) *undoing {
	u := &undoing{Hash: hashFor(commit), name: name}

	// Git may leave the line endings as they are even if a rule applies to them.
	ways := []bool{false}
	if c.writesCRLF(given) {
		ways = append(ways, true)
	}

	for _, strips := range ways {
		w := &way{converts: len(ways) == 2, auto: isAuto(given), strips: strips}

		// Without this the name of the file on the disk is the one to compare.
		if strips || given.ident == "set" {
			w.stores = hashFor(commit)
			// Git's name for a file starts with its size.
			_, _ = fmt.Fprintf(w.stores, "blob %s\x00", size)
		}

		if strips {
			w.endings.old, w.endings.new = []byte("\r\n"), []byte("\n")
		}

		if given.ident == "set" {
			w.ident.old, w.ident.new = []byte("$Id: "+name+" $"), []byte("$Id$")
			w.again.old, w.again.new = w.ident.new, w.ident.old
		}

		u.ways = append(u.ways, w)
	}

	return u
}

func (u *undoing) Write(content []byte) (int, error) {
	// The header for the file on the disk comes first, and on its own.
	if u.begun {
		for _, way := range u.ways {
			way.write(content)
		}
	}

	u.begun = true

	return u.Hash.Write(content)
}

// Sum is what womm asks for when it has read the file.
func (u *undoing) Sum(before []byte) []byte {
	for _, way := range u.ways {
		way.end()

		u.right = u.right || way.isGits() && hex.EncodeToString(cmp.Or(way.stores, u.Hash).Sum(nil)) == u.name
	}

	// They would take much memory for many files.
	u.ways = nil

	return u.Hash.Sum(before)
}

// way is one way in which git can have written a file.
type way struct {
	// stores names what git stores, if this is how it wrote the file.
	stores hash.Hash
	// converts says whether git writes CRLF at all, auto that it first looks at the
	// file, and strips that it has done so here.
	converts, auto, strips bool
	endings, ident         replacer
	text                   text
	// again puts each ident back as git does. Two contents of the disk can become
	// the same without their idents, so pending keeps what it has still to give, and
	// differs says that it gave something else.
	again   replacer
	pending []byte
	differs bool
}

func (w *way) write(content []byte) {
	content = w.endings.replace(content)
	w.text.count(content)

	if w.ident.old != nil {
		w.pending = append(w.pending, content...)
	}

	w.name(w.ident.replace(content))
}

func (w *way) name(content []byte) {
	if w.stores != nil {
		_, _ = w.stores.Write(content)
	}

	if w.ident.old != nil {
		w.expect(w.again.replace(content))
	}
}

// expect compares the next bytes that git writes with those on the disk.
func (w *way) expect(content []byte) {
	w.differs = w.differs || !bytes.HasPrefix(w.pending, content)
	if w.differs {
		w.pending = nil
	} else {
		w.pending = append(w.pending[:0], w.pending[len(content):]...)
	}
}

func (w *way) end() {
	held := w.endings.held
	w.endings.old = nil
	w.write(held)

	w.name(w.ident.held)
	w.expect(w.again.held)
}

// isGits says whether git's rules lead to the file as it is.
func (w *way) isGits() bool {
	if w.differs || len(w.pending) > 0 {
		return false
	}

	converted := w.converts && w.text.isConverted(w.auto)
	if !w.strips {
		return !converted
	}

	// Git writes every LF as CRLF, except where there is one already.
	return converted && w.text.crlf == 0 && w.endings.made == w.text.seen['\n']
}

// text counts what git goes by when it decides about line endings.
type text struct {
	seen [256]int
	crlf int
	last byte
}

func (t *text) count(content []byte) {
	if len(content) == 0 {
		return
	}

	if t.last == '\r' && content[0] == '\n' {
		t.crlf++
	}

	for _, char := range content {
		t.seen[char]++
	}

	t.crlf += bytes.Count(content, []byte("\r\n"))
	t.last = content[len(content)-1]
}

// isConverted says whether git writes CRLF for content with these counts, by the
// rules of git's convert.c.
func (t *text) isConverted(auto bool) bool {
	if t.seen['\n'] == t.crlf || !auto {
		return t.seen['\n'] > t.crlf
	}

	printable, other := 0, 0

	for char, count := range &t.seen {
		if char >= ' ' && char != 0x7f || strings.ContainsRune("\b\t\f\x1b", rune(char)) {
			printable += count
		} else if char != '\n' {
			other += count
		}
	}

	if t.last == 0x1a {
		// It ended files on old systems.
		other--
	}

	return t.seen['\r'] == 0 && t.seen[0] == 0 && printable/128 >= other
}

// replacer replaces a text in content that comes in parts. It holds back the end
// of a part, where the text may begin.
type replacer struct {
	old, new, held, out []byte
	made                int
}

func (r *replacer) replace(content []byte) []byte {
	if len(r.old) == 0 {
		return content
	}

	r.held = append(r.held, content...)
	r.out = slices.Grow(r.out[:0], len(r.held))
	rest := r.held

	for i := bytes.Index(rest, r.old); i >= 0; i = bytes.Index(rest, r.old) {
		r.out = append(append(r.out, rest[:i]...), r.new...)
		rest = rest[i+len(r.old):]
		r.made++
	}

	held := min(len(rest), len(r.old)-1)
	r.out = append(r.out, rest[:len(rest)-held]...)
	r.held = append(r.held[:0], rest[len(rest)-held:]...)

	return r.out
}

// uncertain returns those of these files about which womm cannot tell whether git
// wrote them: it cannot undo a filter or an encoding, and some content is lost when
// git converts it.
func (c *conversion) uncertain(ctx context.Context, repository *git.Repository, different []git.TreeEntry, given map[string]attributes) (map[string]bool, error) {
	uncertain := make(map[string]bool)

	var endings, idents bool

	for _, entry := range different {
		rules := given[entry.Path]
		uncertain[entry.Path] = c.isOpaque(&rules)
		endings = endings || c.writesCRLF(&rules) && !isAuto(&rules)
		idents = idents || rules.ident == "set"
	}

	// Both read every file that git stores, and none on the disk.
	outside := *repository
	outside.Root = ""

	if endings {
		output, err := outside.Run(ctx, &git.Command{Args: []string{"ls-files", "--eol", "-z"}})
		if err != nil {
			return nil, err
		}

		for line := range strings.SplitSeq(string(output), "\x00") {
			// The CRLF that a file had before look like those that git makes.
			facts, path, _ := strings.Cut(line, "\t")
			if rules := given[path]; (strings.HasPrefix(facts, "i/mixed") || strings.HasPrefix(facts, "i/-text")) && c.writesCRLF(&rules) && !isAuto(&rules) {
				uncertain[path] = true
			}
		}
	}

	if idents {
		output, err := outside.Run(ctx, &git.Command{Args: []string{"grep", "--cached", "--no-color", "-l", "-z", "-F", "-e", "$Id:", "-e", "$$Id$", "-e", "$I$Id$"}})
		if err != nil && !isNo(err) {
			return nil, err
		}

		for path := range strings.SplitSeq(string(output), "\x00") {
			// Git also replaces an ident that was already written out, and it can
			// miss one that comes after the start of another.
			if given[path].ident == "set" {
				uncertain[path] = true
			}
		}
	}

	return uncertain, nil
}
