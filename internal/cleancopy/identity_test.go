package cleancopy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func assertIdentity(t *testing.T, made *Copy, want Identity) {
	t.Helper()

	if got, err := made.Identity(); got != want || err != nil {
		t.Errorf("Identity = %q, %v, want %q", got, err, want)
	}
}

func TestIdentity(t *testing.T) {
	t.Parallel()

	aside := func(act func(path string) error) func(path string) error {
		return func(path string) error { return errors.Join(os.Rename(path, path+".moved"), act(path)) }
	}
	parentAside := func(act func(parent string) error) func(path string) error {
		return func(path string) error { return aside(act)(filepath.Dir(path)) }
	}
	linkTo := func(suffix string) func(path string) error {
		return func(path string) error { return os.Symlink(path+suffix, path) }
	}
	nothing := func(string) error { return nil }
	folder := func(path string) error { return os.MkdirAll(path, 0o700) }

	for name, test := range map[string]struct {
		act  func(path string) error
		want Identity
	}{
		"untouched":        {nothing, Same},
		"other content":    {func(path string) error { return os.RemoveAll(path + "/src") }, Same},
		"closed":           {func(path string) error { return chmod(path, 0) }, Same},
		"moved and back":   {aside(func(path string) error { return os.Rename(path+".moved", path) }), Same},
		"moved":            {aside(nothing), Gone},
		"deleted":          {os.RemoveAll, Gone},
		"folder":           {aside(folder), Other},
		"the same content": {aside(func(path string) error { return os.CopyFS(path, os.DirFS(path+".moved")) }), Other},
		"file":             {aside(func(path string) error { return os.WriteFile(path, nil, 0o600) }), Other},
		"pipe":             {aside(func(path string) error { return syscall.Mkfifo(path, 0o600) }), Other},
		"link to itself":   {aside(linkTo(".moved")), Other},
		"link elsewhere":   {aside(func(path string) error { return os.Symlink(filepath.Dir(path), path) }), Other},
		"link to nothing":  {aside(linkTo(".missing")), Other},

		"parent moved":        {parentAside(nothing), Gone},
		"parent is a file":    {parentAside(func(parent string) error { return os.WriteFile(parent, nil, 0o600) }), Gone},
		"parent made again":   {parentAside(func(parent string) error { return folder(parent + "/project") }), Other},
		"parent is a link":    {parentAside(linkTo(".moved")), Same},
		"link to other place": {parentAside(func(parent string) error { return errors.Join(folder(parent+".new/project"), linkTo(".new")(parent)) }), Other},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			made := handmade(t)
			must(t, test.act(made.path))
			assertIdentity(t, made, test.want)

			// Looking changes nothing.
			assertIdentity(t, made, test.want)

			if name == "closed" {
				must(t, chmod(made.path, 0o700))
			}
		})
	}
}

// The disk may not give the number of the deleted folder to the next one.
func TestIdentityOfNextFolder(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	for range 20 {
		must(t, os.RemoveAll(made.path), os.Mkdir(made.path, 0o700))
		assertIdentity(t, made, Other)
	}
}

func TestIdentityAfterRemove(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	ctx, cancel := context.WithCancel(t.Context())

	made.reached = func(point string) {
		if point == "entry removed" {
			assertIdentity(t, made, Same)
			cancel()
		}
	}

	if err := made.Remove(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Remove = %v, want that it was stopped", err)
	}

	assertIdentity(t, made, Same)

	_, err := made.top.Stat(".")
	must(t, err)

	// The top folder may only be closed once nothing can pass for it any more.
	made.at("removal known", func() {
		_, err = made.top.Stat(".")
		must(t, err)

		if !made.removed.Load() {
			t.Error("the removal is not known yet")
		}
	})
	must(t, made.Remove(t.Context()))
	assertIdentity(t, made, Gone)

	if _, err = made.top.Stat("."); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the top folder after the removal: %v, want that it is closed", err)
	}

	// The next folder may have the number now, and here it has.
	must(t, os.Mkdir(made.path, 0o700))
	made.made, err = os.Lstat(made.path)
	must(t, err)
	assertIdentity(t, made, Other)
	assertVerifies(t, made, "the clean copy itself was removed or replaced")
}

// What womm had seen a moment before is no answer any more.
func TestIdentityWhenRemoveEnds(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	made.at("path looked at", func() {
		must(t, made.Remove(t.Context()), os.Mkdir(made.path, 0o700))
	})

	assertIdentity(t, made, Other)
}

// Whoever looks while Remove ends sees the folder or nothing, and never another one.
func TestIdentityDuringRemove(t *testing.T) {
	t.Parallel()

	for range 20 {
		lookWhileRemoving(t, handmade(t))
	}
}

func lookWhileRemoving(t *testing.T, made *Copy) {
	t.Helper()

	looked, over := make(chan error, 1), make(chan struct{})

	go func() {
		defer close(looked)

		for {
			select {
			case <-over:
				return
			default:
			}

			if found, err := made.Identity(); err != nil || found == Other {
				looked <- errors.Join(err, errNotMade)

				return
			} else if found == Gone {
				return
			}
		}
	}()

	err := made.Remove(t.Context())
	close(over)
	must(t, err, <-looked)
	assertIdentity(t, made, Gone)
}

func TestIdentityIsUnknown(t *testing.T) {
	t.Parallel()

	made := handmade(t)
	parent := filepath.Dir(made.path)
	must(t, os.Rename(parent, parent+".moved"), os.Symlink(parent, parent))

	found, err := made.Identity()
	if found != "" || !errors.Is(err, syscall.ELOOP) {
		t.Errorf("Identity = %q, %v, want %v", found, err, syscall.ELOOP)
	}

	assertSays(t, err, "could not find out", "folders above it")

	found, err = claimed(t).Identity()
	if found != "" || !errors.Is(err, errNoCopy) {
		t.Errorf("Identity without a checkout = %q, %v, want %v", found, err, errNoCopy)
	}
}
