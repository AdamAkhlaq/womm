package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
)

// Listing is what womm keeps on the disk, for every project of the user.
type Listing struct {
	// Root is womm's folder. It may not exist, and then there is nothing else here.
	Root string
	// Owners are in the order of Of and ID.
	Owners []*Owner

	// Bytes is what everything takes. That is a little more than all the items, because
	// it includes the folders between Root and them.
	Bytes int64
	// Err is the first error of any item. If it is not nil, Bytes is too low.
	Err error
}

// Owner is what some of womm's files belong to.
type Owner struct {
	Of Of
	// ID is the name that Storage gives to a working folder or a project. Nothing says
	// which path it was made from. It is empty for Shared.
	ID string
	// Items has each Kind at most once, in the order in which they were found.
	Items []*Item
}

// Of is the sort of an Owner.
type Of string

// The sorts of owners. What belongs to a working folder is used under the lock of the
// same ID. What belongs to a project is used by runs in all its worktrees.
const (
	Folder  Of = "folder"
	Project Of = "project"
	Shared  Of = "shared"
)

// Kind is what womm keeps a file for.
type Kind string

// The kinds. The first three belong to a working folder, the next two to a project.
const (
	CleanCopy   Kind = "clean copy"
	SetupCaches Kind = "setup caches"
	Logs        Kind = "logs"
	Snapshots   Kind = "snapshots"
	// Results are passes, and what the last run saw of each check.
	Results Kind = "results"
	// Unfinished is what a run is writing, or what a killed run left.
	Unfinished Kind = "unfinished"
	// Bookkeeping is the locks, the files of runs and the reserved ports. It must never be
	// removed, because two runs could then use the same copy or port.
	Bookkeeping Kind = "bookkeeping"
	// Unknown is what this womm has no name for, such as the files of a newer one, or a
	// folder that it could not look into. It must never be removed.
	Unknown Kind = "unknown"
)

// Item is all of one Kind that belongs to one Owner.
type Item struct {
	Kind Kind
	// Paths are absolute. A folder stands for everything in it.
	Paths []string

	// Bytes is what it takes on the disk. Removing it may free less, because a file can
	// have another name outside womm's folder, or share its content with another file. A
	// file with several names counts once in the whole Listing, where it is found first.
	Bytes int64
	// Files is the number of names of everything but folders.
	Files int
	// Err is the first thing that could not be looked at. If it is not nil, Bytes and Files
	// are too low.
	Err error
}

// folderOnly goes after the name of a folder to open. If a named pipe has the name by then,
// opening fails, and does not wait for somebody to write to it.
const folderOnly = "/."

const anID = `/(?P<id>([a-z0-9]+-)*[a-z2-7]{16})`

// folderName matches an id after a slash.
var folderName = at(anID)

// between matches the folders that only hold places.
var between = regexp.MustCompile(`^(copies|locks|runs|tmp|` + version + `(/(folders|projects)(` + anID + `)?)?)$`)

// places says what each path in womm's folder is. The first that matches decides, and the
// last matches everything.
var places = []place{
	{at(`copies` + anID), Folder, CleanCopy},
	{at(`(locks|runs)` + anID), Folder, Bookkeeping},
	{at(`tmp` + anID + `\.\d+`), Folder, Unfinished},
	{at(`ports`), Shared, Bookkeeping},
	{at(version + `/folders` + anID + `/setup`), Folder, SetupCaches},
	{at(version + `/folders` + anID + `/logs`), Folder, Logs},
	{at(version + `/folders` + anID + `(/.+)?`), Folder, Unknown},
	{at(version + `/projects` + anID + `/git`), Project, Snapshots},
	{at(version + `/projects` + anID + `/git\.new-.+`), Project, Unfinished},
	{at(version + `/projects` + anID + `/(passes|last-seen|last-seen-files)`), Project, Results},
	{at(version + `/projects` + anID + `(/.+)?`), Project, Unknown},
	{at(`.*`), Shared, Unknown},
}

type place struct {
	path *regexp.Regexp
	of   Of
	kind Kind
}

func at(path string) *regexp.Regexp { return regexp.MustCompile(`(?s)^` + path + `$`) }

// List looks at everything in womm's folder in the user's cache folder, whatever project
// it belongs to. It needs no lock and changes nothing, so a run can go on meanwhile, and
// what it removes may or may not be counted.
//
// What cannot be looked at is an Err in the Listing. List itself returns an error, and no
// Listing, when cacheDir is not absolute, when womm's folder cannot be opened or is one that
// Open refuses for what it is, and when ctx ends while there is more to look at.
func List(ctx context.Context, cacheDir string) (*Listing, error) {
	return list(ctx, cacheDir, func(string) {})
}

// list calls reached for each folder, womm's own first, between looking at it and opening it.
func list(ctx context.Context, cacheDir string, reached func(path string)) (*Listing, error) {
	path, err := rootIn(cacheDir)
	if err != nil {
		return nil, err
	}

	l := &lister{listing: &Listing{Root: path}, seen: map[syscall.Stat_t]bool{}, reached: reached}

	folder, info, err := openPrivate(path, reached)
	if err != nil {
		return nil, err
	}

	if folder == nil {
		return l.listing, nil
	}

	defer func() { _ = folder.Close() }()

	l.top = system(info)
	l.count(info, nil)

	err = l.walk(ctx, folder, "", nil)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(l.listing.Owners, func(a, b *Owner) int {
		return cmp.Or(cmp.Compare(a.Of, b.Of), cmp.Compare(a.ID, b.ID))
	})

	return l.listing, nil
}

// openPrivate opens womm's folder if it is one that womm may use. Without any there is no
// error and nothing else.
func openPrivate(path string, reached func(path string)) (*os.Root, fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, cannotList(path, err)
	}

	err = inspectAt(path, info, os.Geteuid())
	if err != nil {
		return nil, nil, err
	}

	reached("")

	folder, err := os.OpenRoot(path + folderOnly)
	if err != nil {
		return nil, nil, cannotList(path, err)
	}

	if err = confirm(folder, info); err != nil {
		_ = folder.Close()

		return nil, nil, cannotList(path, err)
	}

	return folder, info, nil
}

type lister struct {
	listing *Listing
	// top is womm's folder.
	top *syscall.Stat_t
	// seen has the files with several names, by nothing but Dev and Ino.
	seen    map[syscall.Stat_t]bool
	reached func(path string)
}

// walk looks at everything in a folder. Its path is relative to womm's. The item is nil for
// a folder between womm's and the items.
func (l *lister) walk(ctx context.Context, folder *os.Root, path string, item *Item) error {
	names, err := namesIn(folder)
	if err != nil {
		l.fail(path, item, err)
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return fmt.Errorf("womm was stopped before it had looked at everything in %q: %w. Try again", l.listing.Root, context.Cause(ctx))
		}

		if err := l.look(ctx, folder, name, filepath.Join(path, name), item); err != nil {
			return err
		}
	}

	return nil
}

// look counts what is at a path, with everything in it. The error is only for a stop.
func (l *lister) look(ctx context.Context, parent *os.Root, name, path string, item *Item) error {
	info, err := parent.Lstat(name)
	if err != nil {
		l.fail(path, item, err)

		return nil
	}

	if item == nil && (!info.IsDir() || !between.MatchString(path)) {
		item = l.item(path)
	}

	// Only for folders, because an overlay can give its files other numbers.
	if info.IsDir() && system(info).Dev != l.top.Dev {
		l.fail(path, item, errors.New("it is on another disk than womm's folder"))

		return nil
	}

	l.count(info, item)

	if !info.IsDir() {
		return nil
	}

	l.reached(path)

	folder, err := enter(parent, name, info)
	if err != nil {
		l.fail(path, item, err)

		return nil
	}

	defer func() { _ = folder.Close() }()

	return l.walk(ctx, folder, path, item)
}

// count does not add the folders between womm's and the items to any item.
func (l *lister) count(info fs.FileInfo, item *Item) {
	status := system(info)

	if !info.IsDir() {
		item.Files++

		if status.Nlink > 1 {
			this := syscall.Stat_t{Dev: status.Dev, Ino: status.Ino}
			if l.seen[this] {
				return
			}

			l.seen[this] = true
		}
	}

	bytes := status.Blocks * 512
	l.listing.Bytes += bytes

	if item != nil {
		item.Bytes += bytes
	}
}

// fail notes an error, unless what it is about has gone in the meantime.
func (l *lister) fail(path string, item *Item, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		return
	}

	if item == nil {
		item = l.item(path)
	}

	err = cannotList(filepath.Join(l.listing.Root, path), err)
	item.Err = cmp.Or(item.Err, err)
	l.listing.Err = cmp.Or(l.listing.Err, err)
}

// item returns the item that a path belongs to, and adds the path to it.
func (l *lister) item(path string) *Item {
	owner, kind := l.place(path)

	i := slices.IndexFunc(owner.Items, func(item *Item) bool { return item.Kind == kind })
	if i < 0 {
		i = len(owner.Items)
		owner.Items = append(owner.Items, &Item{Kind: kind})
	}

	item := owner.Items[i]
	item.Paths = append(item.Paths, filepath.Join(l.listing.Root, path))

	return item
}

func (l *lister) place(path string) (*Owner, Kind) {
	i := slices.IndexFunc(places, func(p place) bool { return p.path.MatchString(path) })
	matched := places[i]

	var id string
	if group := matched.path.SubexpIndex("id"); group > 0 {
		id = matched.path.FindStringSubmatch(path)[group]
	}

	i = slices.IndexFunc(l.listing.Owners, func(o *Owner) bool { return o.Of == matched.of && o.ID == id })
	if i < 0 {
		i = len(l.listing.Owners)
		l.listing.Owners = append(l.listing.Owners, &Owner{Of: matched.of, ID: id})
	}

	return l.listing.Owners[i], matched.kind
}

// enter opens a folder that was looked at. The error is fs.ErrNotExist if it has gone, also
// when something else has its name now, such as a link to another folder.
func enter(parent *os.Root, name string, seen fs.FileInfo) (*os.Root, error) {
	folder, err := parent.OpenRoot(name + folderOnly)
	if err != nil {
		if now, lookErr := parent.Lstat(name); lookErr == nil && !os.SameFile(now, seen) {
			return nil, fs.ErrNotExist
		}

		return nil, err
	}

	if err = confirm(folder, seen); err != nil {
		_ = folder.Close()

		return nil, err
	}

	return folder, nil
}

func confirm(folder *os.Root, seen fs.FileInfo) error {
	itself, err := folder.Stat(".")
	if err == nil && !os.SameFile(itself, seen) {
		return fs.ErrNotExist
	}

	return err
}

// namesIn returns what it has read after an error too.
func namesIn(folder *os.Root) ([]string, error) {
	opened, err := folder.Open(".")
	if err != nil {
		return nil, err
	}

	defer func() { _ = opened.Close() }()

	names, err := opened.Readdirnames(-1)
	slices.Sort(names)

	return names, err
}

func system(info fs.FileInfo) *syscall.Stat_t {
	return info.Sys().(*syscall.Stat_t) //nolint:errcheck,forcetypeassert // Always so on Linux and macOS.
}

func cannotList(path string, err error) error {
	return fmt.Errorf("womm could not look at all of %q: %w. Make sure that it is yours, that you may open it and that nothing is mounted there, then try again", path, err)
}
