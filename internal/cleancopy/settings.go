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

	"github.com/AdamAkhlaq/womm/internal/git"
)

const (
	attributesFile = "core.attributesfile"
	// carriedNames are the settings that decide which bytes a checkout writes.
	// The decision note says why others stay behind.
	carriedNames = `^(core\.(autocrlf|eol|attributesfile)|filter\..*\.(clean|smudge|process|required))$`

	// maxValue keeps a value below what a system takes as one argument.
	maxValue = 64 << 10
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
	values, err := effective(ctx, s.Project)
	if err != nil {
		return nil, err
	}

	if values[attributesFile] != "" {
		if fileErr := s.checkAttributesFile(ctx, entries); fileErr != nil {
			return nil, fileErr
		}
	}

	// Git reads this in the common directory, for a linked worktree too.
	path := filepath.Join(s.Project.CommonDir, "info", "attributes")

	file, err := openAttributes(os.OpenFile, path)
	if err != nil || file == nil {
		return &conversion{values: values}, err
	}
	defer func() { _ = file.Close() }()

	attributes, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("womm could not read %q: %w. Make sure that it is a file that you may read, and try again", path, reason(err))
	}

	return &conversion{values: values, attributes: attributes}, nil
}

// effective returns the carried settings that are in force in a repository. Git
// is asked there, so what it includes on a condition counts too.
func effective(ctx context.Context, repository *git.Repository) (map[string]string, error) {
	values := make(map[string]string)

	output, err := repository.Run(ctx, &git.Command{Args: []string{"config", "--null", "--get-regexp", carriedNames}})
	if failure, ok := errors.AsType[*git.CommandError](err); ok && failure.ExitCode == 1 {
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
func openAttributes(open func(string, int, fs.FileMode) (*os.File, error), path string) (*os.File, error) {
	// Without this flag a named pipe would make womm wait.
	file, err := open(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil //nolint:nilnil // The comment above says what this means.
	}

	if err != nil {
		return nil, fmt.Errorf("womm could not open %q, which git reads attributes from: %w. Make sure that you may read it, or remove the setting that names it, and try again", path, reason(err))
	}

	info, err := file.Stat()
	if err == nil && (info.Mode().IsRegular() || path == os.DevNull) {
		return file, nil
	}

	_ = file.Close()

	if err == nil && info.IsDir() {
		return nil, nil //nolint:nilnil // The comment above says what this means.
	}

	return nil, fmt.Errorf("%q, which git reads attributes from, is not a file: %w", path, ErrSetting)
}

// apply gives the copy the same settings. They go into the copy's own
// configuration, so that git commands of a check see the files as the checkout
// did.
func (c *conversion) apply(ctx context.Context, repository *git.Repository) error {
	present, err := effective(ctx, repository)
	if err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(c.values)) {
		value := c.values[name]
		if found, ok := present[name]; ok && found == value {
			continue
		}

		if len(value) > maxValue {
			return fmt.Errorf("%s is longer than %d bytes: %w", name, maxValue, ErrSetting)
		}

		_, err = repository.Run(ctx, &git.Command{Args: []string{"config", "--local", name, value}})
		if failure, ok := errors.AsType[*git.CommandError](err); ok {
			// The value can be long, and hold something private.
			failure.Args = failure.Args[:3]
		}

		if err != nil {
			return err
		}
	}

	// A value can come out otherwise: git before 2.43 loses a line's last carriage
	// return. The developer's own files can also say more about the copy's folder.
	present, err = effective(ctx, repository)
	if err != nil {
		return err
	}

	for name, found := range present {
		if value, ok := c.values[name]; !ok || value != found {
			return fmt.Errorf("%s is not the same in womm's clean copy as in the project: %w", name, ErrSetting)
		}
	}

	if c.attributes == nil {
		return nil
	}

	info := filepath.Join(repository.GitDir, "info")

	return errors.Join(os.MkdirAll(info, folderMode), os.WriteFile(filepath.Join(info, "attributes"), c.attributes, fileMode))
}

// checkFilters looks for a file whose filter is required and has no command at
// all. Git leaves such a file as it is stored and reports success. It fails by
// itself when a command does not work, or when there is only one for clean.
func (c *conversion) checkFilters(ctx context.Context, repository *git.Repository, entries []git.TreeEntry) error {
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

	if len(unusable) == 0 {
		return nil
	}

	var paths strings.Builder

	for _, entry := range entries {
		if strings.HasPrefix(entry.Mode, "100") {
			paths.WriteString(entry.Path + "\x00")
		}
	}

	output, err := repository.Run(ctx, &git.Command{Args: []string{"check-attr", "--cached", "--stdin", "-z", "filter"}, Stdin: []byte(paths.String())})
	if err != nil {
		return err
	}

	// Each file gives its path, the name of the attribute, and its value.
	for fields := range slices.Chunk(strings.Split(string(output), "\x00"), 3) {
		if len(fields) == 3 && unusable[fields[2]] {
			return fmt.Errorf("%q has the filter %q: %w", fields[0], fields[2], ErrFilter)
		}
	}

	return nil
}

// isOn reads a setting that is on or off, and on when nothing sets it.
func isOn(ctx context.Context, repository *git.Repository, args ...string) (bool, error) {
	value, err := repository.Run(ctx, &git.Command{Args: append([]string{"config", "--type=bool", "--default=true", "--get"}, args...)})

	return string(value) == "true\n", err
}

func (c *conversion) has(name string) bool {
	_, found := c.values[name]

	return found
}
