package run

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"syscall"

	"github.com/AdamAkhlaq/womm/internal/engine"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/runenv"
	"github.com/AdamAkhlaq/womm/internal/setupcache"
)

// caching is what a run knows about its setup cache before anything runs. It is nil
// when womm.yml has no setup.cache.
type caching struct {
	// files is what setup depends on, without the content that a clean copy gives it.
	files fingerprint.Files
	// tracked has every path of the snapshot.
	tracked []string
}

// lookAtSetup refuses a setup.files that does not fit the snapshot, so that no command
// has run by then.
func (s *Subject) lookAtSetup(ctx context.Context) error {
	if s.Config.Setup == nil || len(s.Config.Setup.Cache) == 0 {
		return nil
	}

	entries, err := s.Store.Tree(ctx, s.Snapshot.Commit)
	if err != nil {
		return err
	}

	found := &caching{tracked: make([]string, len(entries))}
	for i, entry := range entries {
		found.tracked[i] = entry.Path
	}

	if found.files, err = s.setupFiles(entries); err == nil {
		s.caching = found
	}

	return err
}

// setupCache is the setup cache for the commands in one clean copy.
type setupCache struct {
	subject *Subject
	made    *prepared
	env     *runenv.Environment
	// afresh means that a cache was unusable in this run, so that none is restored.
	afresh bool

	// cache stays nil if womm could not tell what setup depends on.
	cache *setupcache.Cache
	// foreign says, for the user, that something was in the clean copy before setup that
	// womm had not put there. The key does not cover that, so nothing is restored or saved.
	foreign string
}

// Restore implements engine.Cache.
func (c *setupCache) Restore(ctx context.Context, versions []engine.Result) (engine.Restored, error) {
	var err error

	if c.cache, err = c.open(versions); err != nil {
		return engine.Restored{Warning: fmt.Errorf("womm can neither reuse nor save setup in this run, so setup runs: %w", err)}, nil
	}

	found, err := c.made.foreign(ctx, c.subject.caching.tracked)

	switch {
	case ctx.Err() != nil:
		return engine.Restored{}, nil //nolint:nilerr // The run says that it was stopped.
	case err != nil:
		c.foreign = fmt.Sprintf("womm could not find out whether anything else was in the clean copy (%v)", err)
	case found != "":
		c.foreign = fmt.Sprintf("something had made %q in the clean copy", found)
	}

	if c.foreign != "" {
		return engine.Restored{Reason: c.foreign + ". Let no `versions` command leave anything there"}, nil
	}

	if c.afresh {
		return engine.Restored{Reason: "what was saved could not be used, as a warning says"}, nil
	}

	restored, err := c.cache.Restore(ctx)

	switch {
	case errors.Is(err, setupcache.ErrHalfRestored):
		return engine.Restored{}, err
	case ctx.Err() != nil && err != nil:
		return engine.Restored{}, nil //nolint:nilerr // The clean copy is as it was, and the run says that it was stopped.
	case err != nil:
		return engine.Restored{Warning: err}, nil //nolint:nilerr // The clean copy is as it was, so setup can run.
	}

	return engine.Restored{Done: restored.Why == "", Reason: restored.Why, Warning: errors.Join(restored.Left, c.unknown(restored.Unknown))}, nil
}

func (c *setupCache) open(versions []engine.Result) (*setupcache.Cache, error) {
	s := c.subject

	files, err := withContent(s.caching.files, c.made.written)
	if err != nil {
		return nil, err
	}

	input, err := setupInput(s.Config, files, versions, c.env, c.made.copied)
	if err != nil {
		return nil, err
	}

	setup, err := fingerprint.OfSetup(input)
	if err != nil {
		return nil, err
	}

	// Setup may write this path into its files, so the key and the cache get the same.
	place := c.made.folder.Path()

	key, err := setup.CacheKey(place)
	if err != nil {
		return nil, err
	}

	folder, err := s.Storage.SetupCachesDir()
	if err != nil {
		return nil, err
	}

	return setupcache.New(&setupcache.Options{
		Folder: folder, Key: key, Copy: place, Entries: s.Config.Setup.Cache, LeaveOut: slices.Concat(s.caching.tracked, s.Config.Copy),
	})
}

// Save implements engine.Cache.
func (c *setupCache) Save(ctx context.Context) (saved bool, reason string, err error) {
	if c.cache == nil {
		return false, "womm could not tell what it depends on, as a warning says", nil
	}

	if c.foreign != "" {
		return false, c.foreign + " before setup ran", nil
	}

	changed, err := c.made.changedCopy()
	if err != nil {
		return false, "", fmt.Errorf("womm saved no setup cache, because it could not tell whether the `copy` files are as they were copied: %w. Make sure that setup leaves them readable", err)
	}

	if changed != "" {
		return false, fmt.Sprintf("the `copy` file %q is no longer as womm copied it, and a later run would not have that change. Let setup not change it", changed), nil
	}

	made, err := c.cache.Save(ctx)
	if err != nil && ctx.Err() != nil {
		return false, "", nil //nolint:nilerr // The run says that it was stopped.
	}

	var skipped error
	if len(made.Skipped) > 0 {
		skipped = fmt.Errorf("the saved setup lacks what is no file, folder or link: %s. Exclude it in `setup.cache` with a \"!\" entry if no check needs it", some(made.Skipped))
	}

	return err == nil && made.Why == "", made.Why, errors.Join(err, skipped, made.Left, c.unknown(made.Unknown))
}

// unknown warns about what lies among the caches and is none.
func (c *setupCache) unknown(names []string) error {
	// The Finder of macOS leaves one in every folder that it shows.
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == ".DS_Store" })
	if len(names) == 0 {
		return nil
	}

	return fmt.Errorf("the folder of womm's setup caches %q also holds what womm did not make: %s. Move it away if you need it, or else delete it", c.cache.Folder, some(names))
}

// some quotes the first names of a list and says how many more there are.
func some(names []string) string {
	const most = 5

	if len(names) <= most {
		return fmt.Sprintf("%q", names)
	}

	return fmt.Sprintf("%q and %d more", names[:most], len(names)-most)
}

// untouched has the changes of the tracked files or, if there are none, the first copy
// file that is not as it was copied or, if there is none either, what git keeps in
// another way than before.
func (p *prepared) untouched(ctx context.Context) (engine.Touched, error) {
	changes, err := p.folder.Changes(ctx)
	if err != nil || len(changes) > 0 {
		return engine.Touched{Changes: changes}, err
	}

	file, err := p.changedCopy()
	if err != nil {
		return engine.Touched{}, fmt.Errorf("the `copy` files could not be compared: %w", err)
	}

	if file != "" {
		return engine.Touched{CopyFile: file}, nil
	}

	changes, err = p.folder.GitChanges(ctx)

	return engine.Touched{Changes: changes}, err
}

// foreign returns the first path in the clean copy that is neither of the commit nor a
// copy file, or nothing.
func (p *prepared) foreign(ctx context.Context, tracked []string) (string, error) {
	known := map[string]bool{".": true, ".git": true}

	add := func(name string) {
		for ; !known[name]; name = path.Dir(name) {
			known[name] = true
		}
	}

	for _, name := range tracked {
		add(name)
	}

	for i := range p.copied {
		add(p.copied[i].Path)
	}

	found := ""
	err := fs.WalkDir(os.DirFS(p.folder.Path()), ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil || ctx.Err() != nil:
			return cmp.Or(err, context.Cause(ctx))
		case !known[name]:
			found = name

			return fs.SkipAll
		case name == ".git" && entry.IsDir():
			return fs.SkipDir
		}

		return nil
	})

	return found, err
}

// changedCopy returns the first copy file that is not as it was copied, or nothing.
func (p *prepared) changedCopy() (string, error) {
	if len(p.copied) == 0 {
		return "", nil
	}

	top, err := os.OpenRoot(p.folder.Path())
	if err != nil {
		return "", err
	}
	defer func() { _ = top.Close() }()

	for i := range p.copied {
		file := &p.copied[i]

		same, err := file.isIn(top)
		if err != nil {
			return "", err
		}

		if !same {
			return file.Path, nil
		}
	}

	return "", nil
}

// isIn reports whether the file in the clean copy is the one that was copied there.
func (f *copiedFile) isIn(top *os.Root) (bool, error) {
	// A link in the place of a folder leads to a file that a later run may not have.
	for folder := path.Dir(f.Path); folder != "."; folder = path.Dir(folder) {
		if info, err := top.Lstat(folder); err != nil || !info.IsDir() {
			return false, unlessGone(err)
		}
	}

	seen, err := top.Lstat(f.Path)
	if err != nil || !seen.Mode().IsRegular() || (seen.Mode()&0o100 != 0) != f.Executable {
		return false, unlessGone(err)
	}

	// Something that setup left running could put a named pipe there.
	file, err := top.OpenFile(f.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, unlessGone(err)
	}
	defer func() { _ = file.Close() }()

	opened, err := file.Stat()
	if err != nil || !os.SameFile(seen, opened) {
		return false, err
	}

	sum := sha256.New()
	if _, err = io.CopyN(sum, file, seen.Size()+1); !errors.Is(err, io.EOF) {
		return false, err
	}

	return [sha256.Size]byte(sum.Sum(nil)) == f.sum, nil
}

func unlessGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}

	return err
}

// startsAfresh reports whether the commands have to run once more, in a new clean copy
// and without a restore. It puts away what must not be used again, and moves what the
// user has to know from the record to the warnings.
func (c *setupCache) startsAfresh(ctx context.Context, outcome *Outcome) bool {
	record := outcome.Record
	if !record.Cache.Unusable {
		return false
	}

	cause := record.Setup[0].Err

	// Something may have changed the cache itself, which a later restore might not
	// notice. Not even after a stop does the cause say for certain that nothing did.
	outcome.warn(c.remove(ctx))

	if record.Interrupted {
		return false
	}

	outcome.warn(fmt.Errorf("womm could not use what it had saved of an earlier setup, so it began again in a new clean copy and without it: %w", cause))

	for i := range record.Versions {
		if result := &record.Versions[i]; result.Err != nil {
			outcome.warn(fmt.Errorf("%s, before that: %w", result.Command, result.Err))
		}
	}

	for _, warning := range record.Cache.Warnings {
		outcome.warn(warning)
	}

	outcome.Record = nil

	return true
}

// remove returns nothing about a stop, because the cache is gone all the same then.
func (c *setupCache) remove(ctx context.Context) error {
	if c.cache == nil {
		return nil
	}

	err := c.cache.Remove(ctx)
	if ctx.Err() != nil && !errors.Is(err, setupcache.ErrNotRemoved) {
		return nil
	}

	return err
}
