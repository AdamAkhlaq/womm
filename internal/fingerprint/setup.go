package fingerprint

import (
	"path/filepath"
	"slices"
	"strings"
)

// Setup is the fingerprint of a setup and of each part of it, which tell what
// changed.
type Setup struct {
	Fingerprint Fingerprint

	Definition  Fingerprint
	Files       Fingerprint
	Versions    Fingerprint
	Machine     Fingerprint
	Environment Fingerprint
	Copied      Fingerprint
}

// OfSetup makes the fingerprint of a setup. Two setups that the input tells apart
// never have the same one. The input is not changed. Every error is an *InputError.
func OfSetup(input *SetupInput) (Setup, error) {
	// Files that were never gathered would otherwise look like files that do not
	// change.
	if (len(input.Definition.Files) == 0) != (len(input.Files) == 0) {
		return Setup{}, refuse("there are %d patterns in setup.files and %d files for them", len(input.Definition.Files), len(input.Files))
	}

	var setup Setup

	whole := newEncoding("setup")

	for _, part := range []struct {
		label  string
		result *Fingerprint
		encode func() (encoding, error)
	}{
		{"definition", &setup.Definition, input.Definition.encode},
		{"files", &setup.Files, input.Files.encode},
		{"versions", &setup.Versions, input.Versions.encode},
		{"machine", &setup.Machine, input.Machine.encode},
		{"environment", &setup.Environment, input.Environment.encode},
		{"copied files", &setup.Copied, input.Copied.encode},
	} {
		encoded, err := part.encode()
		if err != nil {
			return Setup{}, err
		}

		*part.result = encoded.fingerprint()

		whole.text(part.label)
		whole.text(string(part.result.sum[:]))
	}

	setup.Fingerprint = whole.fingerprint()

	return setup, nil
}

// CacheKey returns the key of the setup cache for the clean copy at a path, which
// is the text that setupcache.Options.Copy gets. It is for setups that OfSetup made.
func (s *Setup) CacheKey(cleanCopy string) (string, error) {
	switch {
	case s.Fingerprint.IsZero():
		return "", refuse("the key of a setup cache needs that of the setup, and there is none")
	case !filepath.IsAbs(cleanCopy) || filepath.Clean(cleanCopy) != cleanCopy:
		return "", refuse("the path of the clean copy, %q, is not an absolute path in its simplest form", cleanCopy)
	}

	e := newEncoding("setup cache")
	e.text(string(s.Fingerprint.sum[:]))
	e.text(cleanCopy)

	return e.fingerprint().String(), nil
}

func (d *SetupDefinition) encode() (encoding, error) {
	if d.Run == "" {
		return nil, refuse("setup has no command")
	}

	e := newEncoding("setup definition")
	e.text(d.Run)
	e.texts(d.Files)
	e.texts(d.Cache)

	return e, nil
}

// The parts below serve the fingerprint of a check too, once there is one.

// submodule is the mode of one. Its folder is empty in the clean copy.
const submodule = "160000"

// hasKind reports whether womm can have written something of this kind for the mode.
// Where git makes no links it writes a file for each, and where the disk has no bit
// for a program every file can look like one, or none.
func (f *File) hasKind() bool {
	switch f.Kind {
	case "file", "executable":
		return f.Mode != submodule
	case "link":
		return f.Mode == "120000"
	default:
		return f.Kind == "" && f.Mode == submodule
	}
}

func (f Files) encode() (encoding, error) {
	files, err := sorted("file", f, func(file File) string { return file.Path })
	if err != nil {
		return nil, err
	}

	e := newEncoding("files")
	e.count(len(files))

	for _, file := range files {
		format := objectFormat(file.Hash)

		switch {
		case format == "":
			return nil, refuse("the file %q has no full object id", file.Path)
		case format != objectFormat(files[0].Hash):
			return nil, refuse("the files %q and %q have object ids of two kinds", files[0].Path, file.Path)
		case !slices.Contains([]string{"100644", "100755", "120000", submodule}, file.Mode):
			return nil, refuse("the file %q has the mode %q, which git gives to no file", file.Path, file.Mode)
		case !file.hasKind():
			return nil, refuse("the file %q with the mode %s is of the kind %q in the clean copy, which womm never writes for it", file.Path, file.Mode, file.Kind)
		case file.Mode == submodule && file.Written != "":
			return nil, refuse("the submodule %q has a hash of its content, and womm writes none", file.Path)
		case file.Mode != submodule && (objectFormat(file.Written) != format || strings.Trim(file.Written, "0") == ""):
			return nil, refuse("the file %q has no full hash of its content in the clean copy", file.Path)
		}

		e.text(file.Path)
		e.text(file.Mode)
		e.text(format)
		e.text(file.Hash)
		e.text(file.Kind)
		e.text(file.Written)
	}

	return e, nil
}

// objectFormat returns git's name for the kind of hash, or nothing.
func objectFormat(hash string) string {
	if strings.Trim(hash, "0123456789abcdef") != "" {
		return ""
	}

	return map[int]string{40: "sha1", 64: "sha256"}[len(hash)]
}

func (v Versions) encode() (encoding, error) {
	e := newEncoding("versions")
	e.count(len(v))

	for i, version := range v {
		if version.Command == "" || !sha256Pattern.MatchString(version.Output) {
			return nil, refuse("versions command %d has no text or no hash of its output", i+1)
		}

		e.text(version.Command)
		e.text(version.Output)
	}

	return e, nil
}

func (m Machine) encode() (encoding, error) {
	if m.OS == "" || m.Arch == "" {
		return nil, refuse("the operating system or the processor type is missing")
	}

	e := newEncoding("machine")
	e.text(m.OS)
	e.text(m.Arch)

	return e, nil
}

func (v Environment) encode() (encoding, error) {
	e := newEncoding("environment")

	for _, list := range []struct {
		setting   string
		variables []Variable
		mayLack   bool
	}{
		{"env.set", v.Set, false},
		{"env.inherit", v.Inherited, true},
	} {
		// Such a name can hold a value, so it is not shown, and no later message
		// has one.
		for _, variable := range list.variables {
			if strings.Contains(variable.Name, "=") {
				return nil, refuse(`the name of a variable in %s contains "="`, list.setting)
			}
		}

		variables, err := sorted("variable", list.variables, func(variable Variable) string { return variable.Name })
		if err != nil {
			return nil, err
		}

		e.count(len(variables))

		for _, variable := range variables {
			value := variable.Value
			if !value.known || value.text == nil && !list.mayLack {
				return nil, refuse("the variable %q in %s has no value", variable.Name, list.setting)
			}

			e.text(variable.Name)
			e.flag(value.text != nil)

			if value.text != nil {
				e.text(*value.text)
			}
		}
	}

	return e, nil
}

func (c CopiedFiles) encode() (encoding, error) {
	files, err := sorted("`copy` file", c, func(file CopiedFile) string { return file.Path })
	if err != nil {
		return nil, err
	}

	e := newEncoding("copied files")
	e.count(len(files))

	for _, file := range files {
		if file.Content.sum == nil {
			return nil, refuse("the content of the `copy` file %q is missing", file.Path)
		}

		e.text(file.Path)
		e.text(*file.Content.sum)
		e.flag(file.Executable)
	}

	return e, nil
}

// sorted returns a copy in the order of the names' bytes. A name that is empty or
// given twice is an error, because one of the two would be wrong.
func sorted[T any](kind string, list []T, name func(T) string) ([]T, error) {
	list = slices.SortedFunc(slices.Values(list), func(a, b T) int { return strings.Compare(name(a), name(b)) })

	for i, item := range list {
		switch {
		case name(item) == "":
			return nil, refuse("a %s has no name", kind)
		case i > 0 && name(item) == name(list[i-1]):
			return nil, refuse("the %s %q is given twice", kind, name(item))
		}
	}

	return list, nil
}
