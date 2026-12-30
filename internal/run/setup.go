package run

import (
	"crypto/sha256"
	"fmt"
	"runtime"
	"slices"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/pattern"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

// copiedFile is what womm keeps of a copy file, whose content is usually a secret.
type copiedFile struct {
	fingerprint.CopiedFile

	// sum is for comparing the file in the clean copy with what was copied there.
	sum [sha256.Size]byte
}

// hashed lets go of the content of the files.
func hashed(files []copyfiles.File) []copiedFile {
	copied := make([]copiedFile, len(files))
	for i, file := range files {
		copied[i] = copiedFile{
			Path: file.Path, Content: fingerprint.ContentOf(file.Content), Executable: file.Executable,
			sum: sha256.Sum256(file.Content),
		}
	}

	return copied
}

// setupFiles returns the files that setup.files selects from all those of the
// snapshot. If an entry selects none, that is a mistake in womm.yml, and the error is
// a *ConfigError. So is an empty list, which config refuses when there is a cache.
func (s *Subject) setupFiles(all []git.TreeEntry) (fingerprint.Files, error) {
	list, err := pattern.Compile(s.Config.Setup.Files)
	if err != nil {
		return nil, fmt.Errorf("womm accepted a malformed `setup.files`. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues: %w", err)
	}

	paths := make([]string, len(all))
	entries := make(map[string]git.TreeEntry, len(all))

	for i, entry := range all {
		paths[i] = entry.Path
		entries[entry.Path] = entry
	}

	selected, err := list.Select(paths, pattern.Options{OnlyByName: configFile})
	if err != nil {
		return nil, s.refused(fmt.Errorf("`setup.files` does not say what setup depends on:\n%w", err))
	}

	files := make(fingerprint.Files, len(selected))
	for i, path := range selected {
		files[i] = fingerprint.File{Path: path, Mode: entries[path].Mode, Hash: entries[path].Hash}
	}

	return files, nil
}

// withContent returns the files with the kind of each in the clean copy and the hash of
// what it holds there, as Copy.Written tells them. Each copy needs its own, because git
// can convert a file in another way in the next one.
func withContent(files fingerprint.Files, written func(path string) (kind, hash string, known bool)) (fingerprint.Files, error) {
	files = slices.Clone(files)

	for i := range files {
		var known bool

		if files[i].Kind, files[i].Written, known = written(files[i].Path); !known {
			return nil, fmt.Errorf("womm does not know what its clean copy holds at %q, which `setup.files` selects. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", files[i].Path)
		}
	}

	return files, nil
}

// setupInput puts together what the setup fingerprint covers. The files are those of
// withContent, and the versions are the results of the versions commands, which have all
// passed.
func setupInput(settings *config.Config, files fingerprint.Files, versions []engine.Result, env *runenv.Environment, copied []copiedFile) (*fingerprint.SetupInput, error) {
	if len(versions) != len(settings.Versions) {
		return nil, fmt.Errorf("womm has the output of %d `versions` commands, and womm.yml has %d. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", len(versions), len(settings.Versions))
	}

	set, inherited := env.Counted()
	input := &fingerprint.SetupInput{
		Definition:  fingerprint.SetupDefinition{Run: settings.Setup.Run, Files: settings.Setup.Files, Cache: settings.Setup.Cache},
		Files:       files,
		Machine:     fingerprint.Machine{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Environment: fingerprint.Environment{Set: counted(set), Inherited: counted(inherited)},
	}

	for i := range versions {
		input.Versions = append(input.Versions, fingerprint.Version{Command: settings.Versions[i], Output: versions[i].Output})
	}

	for i := range copied {
		input.Copied = append(input.Copied, copied[i].CopiedFile)
	}

	return input, nil
}

func counted(variables []runenv.Variable) []fingerprint.Variable {
	list := make([]fingerprint.Variable, len(variables))
	for i, variable := range variables {
		list[i] = fingerprint.Variable{Name: variable.Name, Value: fingerprint.NotSet()}
		if variable.IsSet {
			list[i].Value = fingerprint.SetTo(variable.Value)
		}
	}

	return list
}
