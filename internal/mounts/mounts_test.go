package mounts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPoints(t *testing.T) {
	t.Parallel()

	points, err := Points()
	if err != nil {
		t.Fatal(err)
	}

	if slices.Contains(points, "/") != (runtime.GOOS == "linux") {
		t.Errorf("something is mounted at %q", points)
	}
}

func TestRead(t *testing.T) {
	t.Parallel()

	const rest = " rw,relatime - ext4 /dev/vda rw\n"

	list := filepath.Join(t.TempDir(), "mountinfo")

	for name, test := range map[string]struct {
		content string
		want    []string
		says    string
	}{
		"several":          {"22 1 0:21 / /" + rest + "23 22 0:21 /a /b rw shared:1 master:2 - ext4 /dev/vda rw\n", []string{"/", "/b"}, ""},
		"octal":            {`22 1 0:21 / /a\040b\011c\012d\134040` + rest, []string{"/a b\tc\nd" + `\040`}, ""},
		"without an end":   {"22 1 0:21 / /a" + strings.TrimSuffix(rest, "\n"), []string{"/a"}, ""},
		"empty":            {"", nil, "it is empty"},
		"an empty line":    {"22 1 0:21 / /" + rest + "\n", nil, `the line "\n"`},
		"no mount point":   {"22 1 0:21 /" + rest, nil, "does not understand"},
		"a relative point": {"22 1 0:21 / a" + rest, nil, "does not understand"},
		"no dash":          {"22 1 0:21 / / rw ext4 /dev/vda rw\n", nil, "does not understand"},
		"too short":        {"22 1 0:21 /\n", nil, "does not understand"},
		"only the point":   {"22 1 0:21 / /\n", nil, "does not understand"},
	} {
		if err := os.WriteFile(list, []byte(test.content), 0o600); err != nil {
			t.Fatal(err)
		}

		points, err := read(list)
		if !slices.Equal(points, test.want) || (err == nil) != (test.says == "") {
			t.Errorf("%s: got %q, %v", name, points, err)
		}

		if err != nil && (!strings.Contains(err.Error(), test.says) || !strings.Contains(err.Error(), list) || !strings.Contains(err.Error(), "Make /proc available")) {
			t.Errorf("%s: the message is %v", name, err)
		}
	}

	if _, err := read(list + ".missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v without a list", err)
	}
}
