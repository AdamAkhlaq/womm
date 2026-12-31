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
// snapshot, in their order. If an entry selects none, that is a mistake in womm.yml, and
// the error is a *ConfigError. So is an empty list, which config refuses when there is a
// cache.
func (s *Subject) setupFiles(all []git.TreeEntry) (fingerprint.Files, error) {
	return s.selectFiles(all, s.Config.Setup.Files, "`setup.files`", "setup")
}

// selectFiles does so for any list of patterns. The setting and who depends on the files
// are for the error.
func (s *Subject) selectFiles(all []git.TreeEntry, patterns []string, setting, who string) (fingerprint.Files, error) {
	list, err := pattern.Compile(patterns)
	if err != nil {
		return nil, fmt.Errorf("womm accepted a malformed %s. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues: %w", setting, err)
	}

	selected, err := list.Select(pathsOf(all), pattern.Options{OnlyByName: configFile})
	if err != nil {
		return nil, s.refused(fmt.Errorf("%s does not say what %s depends on:\n%w", setting, who, err))
	}

	files := make(fingerprint.Files, 0, len(selected))

	// Select keeps the order.
	for _, entry := range all {
		if len(files) < len(selected) && entry.Path == selected[len(files)] {
			files = append(files, fingerprint.File{Path: entry.Path, Mode: entry.Mode, Hash: entry.Hash})
		}
	}

	if len(files) != len(selected) {
		return nil, fmt.Errorf("womm found %d of the %d files that %s selects. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", len(files), len(selected), setting)
	}

	return files, nil
}

func pathsOf(entries []git.TreeEntry) []string {
	paths := make([]string, len(entries))
	for i, entry := range entries {
		paths[i] = entry.Path
	}

	return paths
}

// withContent returns the files with the kind of each in the clean copy and the hash of
// what it holds there, as Copy.Written tells them. Each copy needs its own, because git
// can convert a file in another way in the next one.
func withContent(files fingerprint.Files, written func(path string) (kind, hash string, known bool)) (fingerprint.Files, error) {
	files = slices.Clone(files)

	for i := range files {
		var known bool

		if files[i].Kind, files[i].Written, known = written(files[i].Path); !known {
			return nil, fmt.Errorf("womm does not know what its clean copy holds at %q, which counts for a fingerprint. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", files[i].Path)
		}
	}

	return files, nil
}

// setupFingerprint makes that of setup in one clean copy. The files are those of
// setupFiles, and the versions are the results of the versions commands, which have all
// passed.
func setupFingerprint(settings *config.Config, made *prepared, files fingerprint.Files, versions []engine.Result, env *runenv.Environment) (*fingerprint.Setup, error) {
	files, err := withContent(files, made.written)
	if err != nil {
		return nil, err
	}

	input, err := setupInput(settings, files, versions, env, made.copied)
	if err != nil {
		return nil, err
	}

	setup, err := fingerprint.OfSetup(input)
	if err != nil {
		return nil, err
	}

	return &setup, nil
}

// setupInput puts together what the setup fingerprint covers. The files are those of
// withContent.
func setupInput(settings *config.Config, files fingerprint.Files, versions []engine.Result, env *runenv.Environment, copied []copiedFile) (*fingerprint.SetupInput, error) {
	common, err := commonInput(settings, versions, env, copied)
	if err != nil {
		return nil, err
	}

	return &fingerprint.SetupInput{
		Definition: fingerprint.SetupDefinition{Run: settings.Setup.Run, Files: settings.Setup.Files, Cache: settings.Setup.Cache},
		Files:      files, Versions: common.Versions, Machine: common.Machine, Environment: common.Environment, Copied: common.Copied,
	}, nil
}

// commonInput has what counts for setup and for every check alike.
func commonInput(settings *config.Config, versions []engine.Result, env *runenv.Environment, copied []copiedFile) (*fingerprint.CheckInput, error) {
	if len(versions) != len(settings.Versions) {
		return nil, fmt.Errorf("womm has the output of %d `versions` commands, and womm.yml has %d. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", len(versions), len(settings.Versions))
	}

	set, inherited := env.Counted()
	input := &fingerprint.CheckInput{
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
