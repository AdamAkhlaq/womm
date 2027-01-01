package run

import (
	"context"
	"errors"
	"fmt"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/git"
	"github.com/AdamAkhlaq/womm/internal/runenv"
)

// fingerprinter makes the fingerprints for the commands in one clean copy.
type fingerprinter struct {
	subject *Subject
	made    *prepared
	env     *runenv.Environment

	entries []git.TreeEntry
	// everything has every file but womm.yml, once a check has asked for them.
	everything fingerprint.Files
	// uncovered says what no fingerprint covers, if there is anything.
	uncovered error
	// seen has the files of each check that has a fingerprint, also of an uncovered one.
	seen map[string]fingerprint.Files
}

// ofChecks returns the fingerprint of each check, or why it has none. The checks have
// all that they need among them, and the versions commands have all passed.
func (f *fingerprinter) ofChecks(ctx context.Context, checks []config.Check, versions []engine.Result) map[string]engine.CheckFingerprint {
	found := f.make(ctx, checks, versions)
	if f.uncovered == nil {
		return found
	}

	for name := range found {
		each := found[name]
		if made, err := each.Get(); err == nil {
			found[name] = engine.Uncovered(&made, f.uncovered)
		}
	}

	return found
}

// make leaves it to ofChecks to say what the fingerprints do not cover.
func (f *fingerprinter) make(ctx context.Context, checks []config.Check, versions []engine.Result) map[string]engine.CheckFingerprint {
	found := make(map[string]engine.CheckFingerprint, len(checks))
	f.seen = make(map[string]fingerprint.Files, len(checks))
	common, err := f.common(ctx, versions)

	// Each time round makes those whose needs are all made. A check that is never
	// reached has no entry, and so no fingerprint.
	for before := -1; before < len(found); {
		before = len(found)

		for i := range checks {
			check := &checks[i]
			if _, done := found[check.Name]; done || !hasAll(found, check.Needs) {
				continue
			}

			found[check.Name] = f.ofCheck(ctx, check, common, err, found)
		}
	}

	return found
}

func hasAll(found map[string]engine.CheckFingerprint, names []string) bool {
	for _, name := range names {
		if _, made := found[name]; !made {
			return false
		}
	}

	return true
}

// common returns what is the same for every check, with the setup.
func (f *fingerprinter) common(ctx context.Context, versions []engine.Result) (*fingerprint.CheckInput, error) {
	var err error

	if f.entries, err = f.subject.tree(ctx); err != nil {
		return nil, err
	}

	err = f.lookForMore(ctx)
	if err != nil {
		return nil, err
	}

	common, err := commonInput(f.subject.Config, versions, f.env, f.made.copied)
	if err != nil {
		return nil, err
	}

	common.Setup, err = f.setup(versions)

	return common, err
}

// lookForMore notes it if a versions command left something in the clean copy. A command
// can read it, and it is in no fingerprint. It makes no difference whether git ignores it.
func (f *fingerprinter) lookForMore(ctx context.Context) error {
	found, err := f.made.foreign(ctx, pathsOf(f.entries))
	if err != nil {
		return fmt.Errorf("womm could not find out whether anything else was in the clean copy before setup ran: %w. Make sure that every folder there can be read and that enough files may be open at once, which `ulimit -n` shows", err)
	}

	if found != "" {
		f.uncovered = fmt.Errorf("something had made %q in the clean copy before setup ran, and no fingerprint covers that. Let no `versions` command leave anything there: it can write outside the project, or remove the file again", found)
	}

	return nil
}

func (f *fingerprinter) setup(versions []engine.Result) (fingerprint.CheckSetup, error) {
	settings := *f.subject.Config
	if settings.Setup == nil {
		return fingerprint.NoSetup(), nil
	}

	var (
		files fingerprint.Files
		err   error
	)

	// Without any entries, setup can read every file, as if "**" stood there.
	if len(settings.Setup.Files) > 0 {
		files, err = f.subject.setupFiles(f.entries)
	} else if files, err = f.all(); len(files) > 0 {
		every := *settings.Setup
		every.Files = []string{"**"}
		settings.Setup = &every
	}

	if err != nil {
		return fingerprint.CheckSetup{}, err
	}

	setup, err := setupFingerprint(&settings, f.made, files, versions, f.env)
	if err != nil {
		return fingerprint.CheckSetup{}, err
	}

	return fingerprint.WithSetup(setup), nil
}

// ofCheck takes the error of common, and what was found for the checks that this one
// needs.
func (f *fingerprinter) ofCheck(ctx context.Context, check *config.Check, common *fingerprint.CheckInput, err error, found map[string]engine.CheckFingerprint) engine.CheckFingerprint {
	switch {
	case ctx.Err() != nil && !errors.Is(err, git.ErrStillRunning):
		return engine.NotFingerprinted(fmt.Errorf("womm was stopped before it had made the fingerprint: %w", context.Cause(ctx)))
	case err != nil:
		return engine.NotFingerprinted(err)
	}

	input := *common
	input.Definition = f.definition(check)

	for _, name := range check.Needs {
		need := found[name]

		needed, why := need.Get()
		if why != nil {
			return engine.NotFingerprinted(fmt.Errorf("the check %q, which it needs, has no fingerprint: %w", name, why))
		}

		input.Definition.Needs = append(input.Definition.Needs, fingerprint.Need{Name: name, Fingerprint: needed.Fingerprint})
	}

	if input.Files, err = f.files(check); err != nil {
		return engine.NotFingerprinted(err)
	}

	// The commit is only text to OfCheck. Its files are from the same repository, and so
	// their hashes are of one kind.
	if commit := input.Definition.Commit; check.UsesGit && len(input.Files) > 0 && len(commit) != len(input.Files[0].Hash) {
		return engine.NotFingerprinted(fmt.Errorf("the commit %q and the files of the check have hashes of two kinds. This is a fault in womm, so please report it at https://github.com/AdamAkhlaq/womm/issues", commit))
	}

	made, err := fingerprint.OfCheck(&input)
	if err != nil {
		return engine.NotFingerprinted(err)
	}

	f.seen[check.Name] = input.Files

	return engine.Fingerprinted(&made)
}

// definition leaves out the needs.
func (f *fingerprinter) definition(check *config.Check) fingerprint.CheckDefinition {
	settings := f.subject.Config
	definition := fingerprint.CheckDefinition{
		Run: check.Run, Dir: check.Dir, Timeout: check.Timeout, UsesGit: check.UsesGit,
		Before: settings.Before, After: settings.After, Ports: settings.Ports,
	}

	// The commit is what the commands get as WOMM_COMMIT, and its history what they see.
	if check.UsesGit {
		definition.Commit, definition.History = f.subject.Snapshot.Commit, f.made.history
	}

	return definition
}

// files returns what the check depends on. The list is never nil without an error.
func (f *fingerprinter) files(check *config.Check) (fingerprint.Files, error) {
	if check.Files != nil {
		files, err := f.subject.checkFiles(f.entries, check)
		if err != nil {
			return nil, err
		}

		return withContent(files, f.made.written)
	}

	return f.all()
}

// all returns every file but womm.yml, as "**" would select them.
func (f *fingerprinter) all() (fingerprint.Files, error) {
	if f.everything != nil {
		return f.everything, nil
	}

	files := make(fingerprint.Files, 0, len(f.entries))

	for _, entry := range f.entries {
		if entry.Path != configFile {
			files = append(files, fingerprint.File{Path: entry.Path, Mode: entry.Mode, Hash: entry.Hash})
		}
	}

	var err error

	f.everything, err = withContent(files, f.made.written)

	return f.everything, err
}

// tree lists the files of the snapshot, and asks git only if nobody has yet.
func (s *Subject) tree(ctx context.Context) ([]git.TreeEntry, error) {
	if s.entries != nil {
		return s.entries, nil
	}

	var err error

	s.entries, err = s.Store.Tree(ctx, s.Snapshot.Commit)

	return s.entries, err
}
