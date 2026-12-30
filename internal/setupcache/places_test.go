package setupcache

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

// Another program puts a link in the place of a folder, at each step until womm has opened
// the caches and the copy. The link leads to the same folders with other content.
func TestLinkInThePlaceOfAFolder(t *testing.T) {
	t.Parallel()

	calls := map[string]func(c *Cache, ctx context.Context) error{
		"save": func(c *Cache, ctx context.Context) error { _, err := c.Save(ctx); return err },
		"restore": func(c *Cache, ctx context.Context) error {
			restored, err := c.Restore(ctx)
			if err == nil && restored.Why != "" {
				err = errors.New(restored.Why)
			}

			return err
		},
		"remove": (*Cache).Remove,
		"use":    func(c *Cache, ctx context.Context) error { _, err := c.Used(ctx); return err },
	}

	for name, call := range calls {
		for _, folder := range []string{"", "/to", "/from"} {
			// A restore opens the copy, the caches and the cache after five steps.
			for step := 1; step <= 8; step++ {
				t.Run(fmt.Sprintf("%s, the place%s, step %d", name, folder, step), func(t *testing.T) {
					t.Parallel()

					testSwap(t, call, name, folder, step)
				})
			}
		}
	}
}

func testSwap(t *testing.T, call func(*Cache, context.Context) error, name, folder string, step int) {
	t.Helper()

	c, p := caching(t)
	top := filepath.Dir(p.to)
	here, elsewhere, moved := top+"/here", top+"/elsewhere", top+"/moved"
	must(t, os.Mkdir(here, 0o700), os.Rename(p.to, here+"/to"), os.Rename(p.from, here+"/from"))
	c.Folder, c.Copy = here+"/to", here+"/from"

	c.mustSave(t)
	putCache(t, c.Folder, other, past, "file")
	putCache(t, c.Folder, oldest, past.Add(-time.Hour), "file")
	must(t, os.Mkdir(elsewhere, 0o700), newTransfer(nil).run(t.Context(), here, elsewhere))

	const wrong = "elsewhere"
	for _, file := range []string{"/from/node_modules/file", "/to/" + key + "/content/node_modules/file"} {
		must(t, os.WriteFile(elsewhere+file, []byte(wrong)[:len("in file")], 0o600))
	}

	if name == "restore" {
		must(t, os.RemoveAll(c.Copy+"/node_modules"))
	}

	at := ""
	c.step(func(nth int, point string) {
		if nth == step {
			at = point

			must(t, os.Rename(here+folder, moved), os.Symlink(elsewhere+folder, here+folder))
		}
	})

	var err error

	gittest.AssertUnchanged(t, elsewhere, func() { err = call(c, t.Context()) })

	if at == "" {
		t.Fatal("nothing was moved")
	}

	// Remove and Used only look at the copy, and do not open it.
	opens := folder != "/from" || name == "save" || name == "restore"
	if early := []string{"links above resolved", "place looked at", "places compared"}; opens && slices.Contains(early, at) && err == nil {
		t.Errorf("there was no error after a move at %q", at)
	}

	caches := map[string]string{"": moved + "/to", "/to": moved, "/from": here + "/to"}[folder]
	if _, gone := os.Lstat(caches + "/" + key); name == "remove" && errors.Is(err, ErrNotRemoved) != (gone == nil) {
		t.Errorf("error = %v after a move at %q, and a look for the cache gave %v", err, at, gone)
	}

	for _, folder := range []string{here, moved} {
		must(t, filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.Name() != "file" {
				return err
			}

			text, err := os.ReadFile(path) //nolint:gosec // The test made it.
			if strings.HasPrefix(wrong, string(text)) {
				t.Errorf("%q holds what is elsewhere after a move at %q", path, at)
			}

			return err
		}))
	}
}

// Another real folder in the place of the caches was not compared with the copy.
func TestAnotherFolderInThePlaceOfTheCaches(t *testing.T) {
	t.Parallel()

	c, p := caching(t)
	putCache(t, p.to, key, past, "file")
	putCache(t, p.outside+"/to", key, past, "file")

	c.reached = func(point string) {
		if point == "places compared" {
			must(t, os.Rename(p.to, p.outside+"/moved"), os.Rename(p.outside+"/to", p.to))
		}
	}

	if err := c.Remove(t.Context()); !errors.Is(err, ErrNotRemoved) || !errors.Is(err, errChanged) {
		t.Errorf("error = %v, want that another program changed it", err)
	}

	assertKeys(t, p.to, key)
	assertKeys(t, p.outside+"/moved", key)

	must(t, os.Rename(p.to, p.outside+"/to"), os.Rename(p.outside+"/moved", p.to))

	restored, err := c.Restore(t.Context())
	if want := fmt.Sprintf("the setup caches in %q cannot be used, so setup runs again: %v", p.to, errChanged); err != nil || restored.Why != want {
		t.Errorf("Restore = %+v, %v, want %q", restored, err, want)
	}
}

// Nothing is mounted here, as in TestMounted.
func TestMountedDuringARestore(t *testing.T) {
	t.Parallel()

	c, p, _ := saved(t)
	putCache(t, p.to, other, past, "file")
	putCache(t, p.to, oldest, past.Add(-time.Hour), "file")

	c.mounts = p.outside + "/mountinfo"
	must(t, os.WriteFile(c.mounts, []byte("1 1 1:1 / / rw - ext4 /dev/vda rw\n"), 0o600))

	c.reached = func(point string) {
		if point == "cache inspected" {
			must(t, os.WriteFile(c.mounts, []byte("1 1 1:1 / /"+mountRest+p.to+"/"+oldest+"/content rw - ext4 /dev/vda rw\n"), 0o600))
		}
	}

	restored, err := c.Restore(t.Context())
	if err != nil || restored.Why != "" || restored.Left == nil || !strings.Contains(restored.Left.Error(), "womm removed no old setup cache, because something is mounted") {
		t.Errorf("Restore = %+v, %v, want the cache restored and no other removed", restored, err)
	}

	assertKeys(t, p.to, key, other, oldest)
}
