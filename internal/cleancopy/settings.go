package cleancopy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unique"

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	attributesFile = "core.attributesfile"
	attributesTree = "attr.tree"
	// carriedNames are the settings that decide which bytes a checkout writes.
	// The decision note says why others stay behind.
	carriedNames = `^(core\.(autocrlf|eol|attributesfile)|attr\.tree|filter\..*\.(clean|smudge|process|required))$`

	// maxValue keeps a value below what a system takes as one argument.
	maxValue = 64 << 10
	// maxAsked is for how many files git is asked for attributes at once.
	maxAsked = 50_000
)

// conversion is what a project says about how its files are written.
type conversion struct {
	// values are those in force in the project, whatever file they come from.
	values map[string]string
	// attributes is the content of the project's info/attributes.
	attributes []byte
}

// conversion reads what a checkout of these files in the project would go by.
func (s *Source) conversion(ctx context.Context, entries []git.TreeEntry) (*conversion, error) {
	values, err := carriedIn(ctx, s.Project)
	if err != nil {
		return nil, err
	}

	// HEAD, for one, is another commit in the project than in a new checkout.
	if tree := values[attributesTree]; tree != "" {
		return nil, fmt.Errorf("attr.tree is %q, which can name something else in womm's clean copy than in the project. Put its rules in `.gitattributes` or in the project's `info/attributes`, and turn attr.tree off for this project with `git config --local attr.tree \"\"`: %w", shorten(tree), ErrSetting)
	}

	// From womm's copy this leads to another place than from the project.
	path := strings.TrimPrefix(values[attributesFile], ":(optional)")
	if path != "" && path[0] != '~' && !filepath.IsAbs(path) && !filepath.IsLocal(path) {
		return nil, fmt.Errorf("core.attributesFile is %q, which leads out of the project's folder: %w", shorten(path), ErrSetting)
	}

	if values[attributesFile] != "" {
		if fileErr := s.checkAttributesFile(ctx, entries); fileErr != nil {
			return nil, fileErr
		}
	}

	// Git reads this in the common directory, for a linked worktree too.
	path = filepath.Join(s.Project.CommonDir, "info", "attributes")

	file, err := openAttributes(os.OpenFile, path)
	if err != nil {
		return nil, err
	}

	if file == nil {
		return &conversion{values: values}, nil
	}
	defer func() { _ = file.Close() }()

	// The file was not too large a moment ago.
	attributes, err := io.ReadAll(io.LimitReader(file, maxFile))
	if err != nil {
		return nil, fmt.Errorf("womm could not read %q: %w. Make sure that it is a file that you may read, and try again", path, reason(err))
	}

	return &conversion{values: values, attributes: attributes}, nil
}

// carriedIn returns the carried settings that are in force in a repository, or
// with --local those that its own file holds. Git is asked there, so what it
// includes on a condition counts too.
func carriedIn(ctx context.Context, repository *git.Repository, where ...string) (map[string]string, error) {
	values := make(map[string]string)

	output, err := repository.Run(ctx, &git.Command{Args: append(append([]string{"config"}, where...), "--null", "--get-regexp", carriedNames)})
	if isNo(err) {
		return values, nil
	}

	if err != nil {
		return nil, err
	}

	for record := range strings.SplitSeq(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		name, value, given := strings.Cut(record, "\n")

		// Git takes a name on its own for true, where that makes sense.
		switch {
		case given || name == "core.eol":
		case name == "core.autocrlf" || strings.HasSuffix(name, ".required"):
			value = "true"
		default:
			return nil, fmt.Errorf("%s has no value: %w", name, ErrSetting)
		}

		values[name] = value
	}

	return values, nil
}

// checkAttributesFile refuses a file on which git would wait for ever, and one
// that is only in the project and that git would not find from the copy.
func (s *Source) checkAttributesFile(ctx context.Context, entries []git.TreeEntry) error {
	output, err := s.Project.Run(ctx, &git.Command{Args: []string{"config", "--null", "--type=path", "--get", attributesFile}})
	if isNo(err) {
		// Newer versions know optional paths, and this one is not there.
		return nil
	}

	if err != nil {
		return err
	}

	path := strings.TrimSuffix(string(output), "\x00")
	inCommit := slices.ContainsFunc(entries, func(entry git.TreeEntry) bool { return entry.Path == filepath.Clean(path) })

	if filepath.IsAbs(path) {
		file, openErr := openAttributes(os.OpenFile, path)
		if file != nil {
			_ = file.Close()
		}

		return openErr
	}

	if _, err := os.Lstat(filepath.Join(s.Project.Root, path)); err == nil && !inCommit {
		return fmt.Errorf("core.attributesFile names %q, which is in the project's folder but not in the commit: %w", path, ErrSetting)
	}

	return nil
}

// openAttributes opens a file that git reads attributes from. It returns nothing
// where git finds none: git passes over a file that is missing, and a folder.
func openAttributes(open opener, path string) (*os.File, error) {
	file, info, err := openNow(open, path, nil)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil //nolint:nilnil // The comment above says what this means.
	}

	if err != nil {
		return nil, fmt.Errorf("womm could not open %q, which git reads attributes from: %w. Make sure that you may read it, or remove the setting that names it, and try again", path, reason(err))
	}

	if info.Mode().IsRegular() && info.Size() < maxFile || path == os.DevNull {
		return file, nil
	}

	_ = file.Close()

	if info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q, which git reads attributes from, has 100 MiB or more, and only some versions of git read such a file: %w", path, ErrSetting)
	}

	if info.IsDir() {
		return nil, nil //nolint:nilnil // The comment above says what this means.
	}

	return nil, fmt.Errorf("%q, which git reads attributes from, is not a file: %w", path, ErrSetting)
}

// apply gives the copy the same settings. They all go into the copy's own
// configuration, so that git commands of a check see the files as the checkout
// did, also without womm's environment.
func (c *conversion) apply(ctx context.Context, repository *git.Repository, top *os.Root) error {
	for _, name := range slices.Sorted(maps.Keys(c.values)) {
		value := c.values[name]
		if len(value) > maxValue {
			return fmt.Errorf("%s is longer than %d bytes: %w", name, maxValue, ErrSetting)
		}

		_, err := repository.Run(ctx, &git.Command{Args: []string{"config", "--local", name, value}})
		if failure, ok := errors.AsType[*git.CommandError](err); ok {
			// The value can be long, and hold something private.
			failure.Args = failure.Args[:3]
		}

		if err != nil {
			return err
		}
	}

	written, err := carriedIn(ctx, repository, "--local")
	if err != nil {
		return err
	}

	if name := different(c.values, written); name != "" {
		return fmt.Errorf("git did not write %s into womm's clean copy as it is in the project. Before 2.43 it loses a carriage return at the end of a value, so a newer git may be all that is needed: %w", name, ErrSetting)
	}

	// The developer's own files can say more about the copy's folder.
	present, err := carriedIn(ctx, repository)
	if err != nil {
		return err
	}

	if name := different(c.values, present); name != "" {
		return fmt.Errorf("%s is not the same in womm's clean copy as in the project: %w", name, ErrSetting)
	}

	// Git LFS writes this into the copy when it is not there, whatever other files
	// say, and nothing may change the copy's settings during the checkout.
	if c.has("filter.lfs.smudge") || c.has("filter.lfs.process") {
		if _, err := repository.Run(ctx, &git.Command{Args: []string{"config", "--local", "lfs.repositoryformatversion", "0"}}); err != nil {
			return err
		}
	}

	if c.attributes == nil {
		return nil
	}

	return errors.Join(top.MkdirAll(".git/info", folderMode), writeNew(top.OpenFile, ".git/info/attributes", c.attributes))
}

// different names a setting that is not the same in both, if there is one.
func different(want, found map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if value, ok := found[name]; !ok || value != want[name] {
			return name
		}
	}

	for _, name := range slices.Sorted(maps.Keys(found)) {
		if _, ok := want[name]; !ok {
			return name
		}
	}

	return ""
}

// checkFilters looks for a file whose filter is required and has no command at
// all. Git leaves such a file as it is stored and reports success. It fails by
// itself when a command does not work, or when there is only one for clean.
func (c *conversion) checkFilters(ctx context.Context, repository *git.Repository, entries []git.TreeEntry, given map[string]attributes) error {
	unusable := make(map[string]bool)

	for name := range c.values {
		filter, found := strings.CutSuffix(name, ".required")
		if !found || c.has(filter+".smudge") || c.has(filter+".process") {
			continue
		}

		required, err := isOn(ctx, repository, name)
		if err != nil {
			return err
		}

		unusable[strings.TrimPrefix(filter, "filter.")] = required
	}

	for _, entry := range entries {
		if filter := given[entry.Path].filter; isFile(entry) && isValue(filter) && unusable[filter] {
			return fmt.Errorf("%q has the filter %q: %w", entry.Path, filter, ErrFilter)
		}
	}

	return nil
}

// attributes are those that decide how a checkout converts a file.
type attributes struct{ filter, encoding, ident, text, crlf, eol string }

func isFile(entry git.TreeEntry) bool { return strings.HasPrefix(entry.Mode, "100") }

// attributesOf asks git for the attributes that the checkout went by, for the
// files among these entries.
func attributesOf(ctx context.Context, repository *git.Repository, entries []git.TreeEntry) (map[string]attributes, error) {
	// Git's answer has the path of each file six times.
	if len(entries) > maxAsked {
		given, err := attributesOf(ctx, repository, entries[:maxAsked])
		if err != nil {
			return nil, err
		}

		others, err := attributesOf(ctx, repository, entries[maxAsked:])
		maps.Copy(given, others)

		return given, err
	}

	var paths strings.Builder

	for _, entry := range entries {
		if isFile(entry) {
			paths.WriteString(entry.Path + "\x00")
		}
	}

	given := make(map[string]attributes)
	if paths.Len() == 0 {
		return given, nil
	}

	// The commit's own files were not on the disk yet when the checkout began. So
	// git must not find one now that core.attributesFile names, and runs outside
	// the working tree.
	outside := *repository
	outside.Root = ""

	output, err := outside.Run(ctx, &git.Command{
		Args:  []string{"check-attr", "--cached", "--stdin", "-z", "filter", "working-tree-encoding", "ident", "text", "crlf", "eol"},
		Stdin: []byte(paths.String()),
	})
	if err != nil {
		return nil, err
	}

	// Each attribute of a file gives the path, its own name and its value. What is
	// kept must not hold on to the whole answer.
	for f := range slices.Chunk(strings.Split(string(output), "\x00"), 6*3) {
		if len(f) == 6*3 {
			given[strings.Clone(f[0])] = unique.Make(attributes{f[2], f[5], f[8], f[11], f[14], f[17]}).Value()
		}
	}

	return given, nil
}

// refuseWords refuses a rule such as `text=set`. Git knows no such value, and does
// something else than for a plain `text`, but check-attr shows both as "set". Only
// a pathspec tells them apart.
func (c *conversion) refuseWords(ctx context.Context, repository *git.Repository, given map[string]attributes) error {
	rules := []string{"text=set", "text=unset", "crlf=set", "crlf=unset", "ident=set"}
	possible := false

	for _, word := range []string{"set", "unset", "unspecified"} {
		// Without a filter of that name, git does nothing for either form.
		if c.has("filter."+word+".smudge") || c.has("filter."+word+".process") || c.has("filter."+word+".required") {
			rules = append(rules, "filter="+word)
			possible = true
		}
	}

	for _, shown := range given {
		possible = possible || shown.ident == "set" || slices.Contains([]string{"set", "unset"}, shown.text) || slices.Contains([]string{"set", "unset"}, shown.crlf)
	}

	if !possible {
		return nil
	}

	found, err := withRules(ctx, repository, given, rules)
	if err != nil || len(found) == 0 {
		return err
	}

	// Only now does it matter which rule it is.
	for _, rule := range rules {
		some, err := withRules(ctx, repository, given, []string{rule})
		if err != nil {
			return err
		}

		if len(some) > 0 {
			name, word, _ := strings.Cut(rule, "=")
			instead := "write `" + map[string]string{"set": "", "unset": "-"}[word] + name + "`"

			if name == "filter" {
				instead = "give the filter another name"
			}

			return fmt.Errorf("%s, with the attribute `%s`: %w. For this one, %s", listed(some), rule, ErrAttribute, instead)
		}
	}

	return fmt.Errorf("%s: %w", listed(found), ErrAttribute)
}

// withRules lists the files with one of these attributes and values written out. It
// goes by the same attributes as attributesOf.
func withRules(ctx context.Context, repository *git.Repository, given map[string]attributes, rules []string) ([]string, error) {
	args := []string{"ls-files", "--cached", "-z", "--"}
	for _, rule := range rules {
		args = append(args, ":(attr:"+rule+")")
	}

	outside := *repository
	outside.Root = ""

	output, err := outside.Run(ctx, &git.Command{Args: args})

	// Git converts no link.
	return slices.DeleteFunc(strings.Split(string(output), "\x00"), func(path string) bool {
		_, isFile := given[path]

		return !isFile
	}), err
}

// isValue says whether an attribute has a value of its own.
func isValue(attribute string) bool {
	return !slices.Contains([]string{"", "unspecified", "unset", "set"}, attribute)
}

// hasFilter says whether a command writes the file.
func (c *conversion) hasFilter(given *attributes) bool {
	filter := "filter." + given.filter

	return isValue(given.filter) && (c.values[filter+".smudge"] != "" || c.values[filter+".process"] != "")
}

// isEncoded says whether the file has another encoding on the disk than in git.
func (a *attributes) isEncoded() bool {
	encoding := strings.ToLower(a.encoding)

	return isValue(encoding) && encoding != "utf-8" && encoding != "utf8"
}

// isOpaque says whether git converts the file in a way that womm does not undo.
func (c *conversion) isOpaque(given *attributes) bool {
	return c.hasFilter(given) || given.isEncoded()
}

// writesCRLF says whether git may change line endings, by the rules of git's
// convert.c for a system on which lines end with LF.
func (c *conversion) writesCRLF(given *attributes) bool {
	text := given.textOrCRLF()

	switch {
	case text == "unset" || given.eol == "lf":
		return false
	case given.eol == "crlf":
		return true
	case text == "input":
		return false
	}

	switch strings.ToLower(c.values["core.autocrlf"]) {
	case "input":
		return false
	case "", "false", "no", "off", "0":
		return (text == "set" || text == "auto") && strings.EqualFold(c.values["core.eol"], "crlf")
	default:
		return true
	}
}

// textOrCRLF is the rule about line endings, which had another name once.
func (a *attributes) textOrCRLF() string {
	// Git takes any value that it does not know as if there were none.
	if slices.Contains([]string{"set", "unset", "auto", "input"}, a.text) {
		return a.text
	}

	return a.crlf
}

// isAuto says whether git looks at the file before it writes CRLF.
func isAuto(given *attributes) bool {
	text := given.textOrCRLF()

	return text == "auto" || text != "set" && given.eol != "crlf"
}

// isOn reads a setting that is on or off, and on when nothing sets it.
func isOn(ctx context.Context, repository *git.Repository, args ...string) (bool, error) {
	value, err := repository.Run(ctx, &git.Command{Args: append([]string{"config", "--type=bool", "--default=true", "--get"}, args...)})

	return string(value) == "true\n", err
}

// isNo says whether git ended with 1, by which some commands mean that they found
// nothing.
func isNo(err error) bool {
	failure, ok := errors.AsType[*git.CommandError](err)

	return ok && failure.ExitCode == 1
}

func (c *conversion) has(name string) bool {
	_, found := c.values[name]

	return found
}
