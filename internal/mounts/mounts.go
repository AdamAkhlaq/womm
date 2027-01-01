// Package mounts says where something is mounted, for code that deletes folders. Device
// numbers do not show a folder of the same file system that is mounted a second time.
package mounts

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
)

// Points returns the paths at which something is mounted. They have no links in them. On
// macOS there is no such list, and it returns nothing.
func Points() ([]string, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}

	return read("/proc/self/mountinfo")
}

func read(list string) ([]string, error) {
	content, err := os.ReadFile(list) //nolint:gosec // It is the system's own list.
	if err != nil {
		return nil, cannotTell(list, err)
	}

	var points []string

	for line := range strings.Lines(string(content)) {
		// After these come any number of optional fields, a dash and three more.
		const mountPoint, options = 4, 5

		fields := strings.Split(strings.TrimSuffix(line, "\n"), " ")
		if len(fields) <= options || !strings.HasPrefix(fields[mountPoint], "/") || !slices.Contains(fields[options+1:], "-") {
			return nil, cannotTell(list, fmt.Errorf("womm does not understand the line %.200q", line))
		}

		// The kernel writes these characters in octal, and no others.
		points = append(points, strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(fields[mountPoint]))
	}

	// Something is mounted at / on every system.
	if len(points) == 0 {
		return nil, cannotTell(list, errors.New("it is empty"))
	}

	return points, nil
}

func cannotTell(list string, err error) error {
	return fmt.Errorf("womm could not read the system's list of what is mounted, %q: %w. Make /proc available as usual, then try again", list, err)
}
