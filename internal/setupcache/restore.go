package setupcache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
)

// ErrHalfRestored means that the clean copy may hold a part of a cache. Nobody else can
// tell that from what setup makes, and setup on top of it may not give what it gives in
// a fresh copy. So the caller must remove the copy, and neither run setup nor a check in
// it. If the same run goes on in a new copy, it runs setup there and does not restore,
// because the same cache could fail again.
var ErrHalfRestored = errors.New("womm restored only a part of the setup cache, so the clean copy cannot be used and has to be made again")

var errNotSaved = errors.New("the files are not the ones that womm saved")

// Restored is what Restore did when it returned no error.
type Restored struct {
	// Why says, for the user, why nothing was restored. Then the copy is as it was, and
	// setup has to run. It is empty when the cache was restored.
	Why string
	// Files and Bytes say how much was restored.
	Files int
	Bytes int64
	// Left says, for the user, what went wrong when the use was recorded or old caches
	// were removed.
	Left error
	// Unknown is as in the result of Used.
	Unknown []string
}

// Restore copies the cache into the clean copy, if there is one that is whole and was
// made for this setup at this path. Then it does what Used does.
//
// Call it in a fresh copy, in place of setup and when nothing else runs there, and hold
// the lock of the working folder. Setup may be skipped only when there is no error and
// Why is empty.
//
// After an error that is ErrHalfRestored, the copy cannot be used any more. After any
// other, it is as it was, and setup can run.
func (c *Cache) Restore(ctx context.Context) (Restored, error) {
	if len(c.Entries) == 0 {
		return Restored{Why: noEntries}, nil
	}

	folder, copied, err := c.checkPlaces()
	if err != nil {
		return Restored{}, fmt.Errorf("womm restored no setup cache, because %w", err)
	}

	caches, err := c.open(folder)
	if err != nil {
		return Restored{Why: fmt.Sprintf("the setup caches in %q cannot be used, so setup runs again: %v", c.Folder, reason(err))}, nil
	}
	defer func() { _ = caches.Close() }()

	found, err := c.restore(ctx, caches, copied)

	switch {
	case err == nil:
	case errors.Is(err, ErrHalfRestored):
		return Restored{}, err
	case ctx.Err() != nil:
		return Restored{}, fmt.Errorf("womm was stopped before it restored the setup cache: %w", context.Cause(ctx))
	case errors.Is(err, errNoCache):
		return Restored{Why: "there is no setup cache for this setup yet"}, nil
	default:
		return Restored{Why: fmt.Sprintf("the setup cache %q cannot be used, so setup runs again: %v", c.Key, err)}, nil
	}

	restored := Restored{Files: found.Files, Bytes: found.Bytes}

	// Something may have been mounted since the first look.
	if err := c.checkMounts(folder.path, copied.path); err != nil {
		restored.Left = notPruned(err)

		return restored, nil
	}

	restored.Unknown, restored.Left = c.used(ctx, caches)

	return restored, nil
}

// restore writes nothing before it has looked at everything. All errors from then on
// are ErrHalfRestored.
func (c *Cache) restore(ctx context.Context, caches *os.Root, copied place) (total, error) {
	to, err := c.open(copied)
	if err != nil {
		return total{}, fmt.Errorf("the clean copy: %w", reason(err))
	}
	defer func() { _ = to.Close() }()

	t := c.transfer(nil)

	cache, err := t.open(caches, c.Key)
	if errors.Is(err, fs.ErrNotExist) {
		return total{}, errNoCache
	}

	if err != nil {
		return total{}, reason(err)
	}
	defer func() { _ = cache.Close() }()

	r, err := readRecord(cache, c.maxRecord)
	if err != nil {
		return total{}, fmt.Errorf("%q: %w", recordName, reason(err))
	}

	from, err := t.open(cache, contentName)
	if err != nil {
		return total{}, fmt.Errorf("%q: %w", contentName, reason(err))
	}
	defer func() { _ = from.Close() }()

	err = c.inspect(ctx, from, to, r)
	if err != nil {
		return total{}, err
	}

	c.reached("cache inspected")

	if ctx.Err() != nil {
		return total{}, context.Cause(ctx)
	}

	err = t.tree(ctx, from, to)

	switch {
	case err == nil && t.total == r.Total:
		return t.total, nil
	case err == nil:
		err = errNotSaved
	case ctx.Err() != nil:
		return total{}, fmt.Errorf("%w. It was stopped first: %w", ErrHalfRestored, context.Cause(ctx))
	}

	return total{}, fmt.Errorf("%w: %w. Make sure that the disk is not full and that no other program writes in womm's storage. If this happens again, remove %q, and setup runs instead", ErrHalfRestored, err, c.Folder+"/"+c.Key)
}

// readRecord accepts only what womm itself writes, to the last byte.
func readRecord(cache *os.Root, limit int64) (*record, error) {
	info, err := cache.Lstat(recordName)

	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errors.New("it is not a file")
	case info.Size() > limit:
		return nil, errors.New("it is too large")
	}

	file, err := openFile(cache, recordName, info)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	text, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, err
	}

	var r record
	if err = json.Unmarshal(text, &r); err != nil {
		return nil, fmt.Errorf("it is damaged: %w", err)
	}

	if r.Version != layoutVersion {
		return nil, fmt.Errorf("it is of version %d, and this womm uses version %d", r.Version, layoutVersion)
	}

	// Go also accepts a field that is there twice, is missing or is spelled in capitals.
	again, err := json.Marshal(&r)
	if err == nil && (!bytes.Equal(again, text) || r.LeftOut == nil || r.Relied == nil) {
		err = errors.New("it is damaged")
	}

	return &r, err
}

// inspect makes sure that a cache is whole, that it was made for this copy, and that
// nothing is in its way there.
func (c *Cache) inspect(ctx context.Context, from, to *os.Root, r *record) error {
	if r.Key != c.Key {
		return fmt.Errorf("it was saved as %q", shorten(r.Key))
	}

	// What setup makes can hold this path as text, so another spelling is another path.
	if string(r.Copy) != c.Copy {
		return fmt.Errorf("it was made at %q, and its files may name that path", shorten(string(r.Copy)))
	}

	ours, err := choose(c.Entries, c.LeaveOut)
	if err != nil {
		return err
	}

	if path, differs := ours.differs(r.LeftOut); differs {
		return fmt.Errorf("%q is a file of the project now and was not there as one when it was saved, or the other way round. If this comes back at every run, make sure that setup leaves that file in its place", shorten(path))
	}

	source, sourceErr := from.Stat(".")
	target, targetErr := to.Stat(".")

	err = errors.Join(sourceErr, targetErr)
	if err != nil {
		return reason(err)
	}

	i := &inspection{transfer: c.transfer(nil), ours: ours, relied: map[string]bool{}}
	i.onDevice, i.copyOn = i.device(source), i.device(target)

	for _, path := range r.Relied {
		i.relied[string(path)] = true
	}

	err = i.folder(ctx, from, to, "", source)
	if err == nil && (i.total != r.Total || len(i.relied) > 0) {
		err = errNotSaved
	}

	return err
}

// differs compares the project's own files that a cache lacks with those that it would
// lack today, and returns one that is not in both.
func (c *choice) differs(leftOut [][]byte) (string, bool) {
	before := make(map[string]bool, len(leftOut))

	for _, path := range leftOut {
		if !c.leaveOut[string(path)] {
			return string(path), true
		}

		before[string(path)] = true
	}

	for _, path := range slices.Sorted(maps.Keys(c.leaveOut)) {
		if c.list.Match(path) && !before[path] {
			return path, true
		}
	}

	return "", false
}

// inspection goes through the content of a cache, and through the clean copy beside it
// as far as that has the same folders. It writes nothing.
type inspection struct {
	*transfer

	// ours says what belongs to the project today.
	ours *choice
	// relied holds the folders of the snapshot that were not found yet.
	relied map[string]bool
	// copyOn is the device of the clean copy.
	copyOn any
}

// folder has nil for to when the clean copy has no such folder.
func (i *inspection) folder(ctx context.Context, from, to *os.Root, below string, info fs.FileInfo) error {
	if err := i.enter(below, info); err != nil {
		return err
	}

	isEmpty := true

	err := i.each(ctx, from, below, func(name string, info fs.FileInfo) error {
		at := i.at
		isEmpty = false

		i.total.add(info)

		if isLink := info.Mode().Type() == fs.ModeSymlink; at == ".git" || !info.Mode().IsRegular() && !info.IsDir() && !isLink {
			return i.reading(errNotSaved)
		}

		exists, err := i.fits(to, name, info)
		if err != nil {
			return i.misfit(err)
		}

		if !info.IsDir() {
			return i.selected(at, false)
		}

		folder, err := i.open(from, name)
		if err != nil {
			return i.reading(err)
		}
		defer func() { _ = folder.Close() }()

		if !exists {
			return i.folder(ctx, folder, nil, at, info)
		}

		beside, err := i.open(to, name)
		if err != nil {
			return i.misfit(err)
		}
		defer func() { _ = beside.Close() }()

		return i.folder(ctx, folder, beside, at, info)
	})

	// A folder that no entry selects was saved only because of what is in it.
	if err == nil && isEmpty && below != "" {
		err = i.selected(below, true)
	}

	return err
}

// selected refuses what no entry selects, because Save cannot have put it there.
func (i *inspection) selected(path string, isFolder bool) error {
	if i.ours.judge(path, isFolder) == notSelected {
		return i.reading(errNotSelected)
	}

	return nil
}

// fits says whether the clean copy has the folder already. Anything else that it has
// there is an error.
func (i *inspection) fits(to *os.Root, name string, info fs.FileInfo) (bool, error) {
	relied := i.relied[i.at]
	delete(i.relied, i.at)

	switch {
	case i.ours.leaveOut[i.at]:
		return false, errInTheWay
	case i.ours.snapshot[i.at] && !relied:
		return false, errors.New("this folder belongs to the project now and did not when the cache was saved")
	}

	var there fs.FileInfo

	err := fs.ErrNotExist
	if to != nil {
		there, err = to.Lstat(name)
	}

	switch {
	case errors.Is(err, fs.ErrNotExist) && relied:
		return false, errors.New("this folder of the project is not there")
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !info.IsDir() || !there.IsDir():
		return false, errInTheWay
	case i.device(there) != i.copyOn:
		return false, errMounted
	default:
		return true, nil
	}
}

func (i *inspection) misfit(err error) error {
	return fmt.Errorf("in the clean copy, %q: %w", shorten(i.at), reason(err))
}
