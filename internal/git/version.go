package git

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	oldestMajor     = 2
	oldestMinor     = 38
	oldestSupported = "2.38"
)

// Builds add their own text after the numbers, such as "2.39.3 (Apple
// Git-145)", "2.45.1.windows.1", "2.50.0-rc1" and "2.40.GIT".
var versionPattern = regexp.MustCompile(`^git version ((\d+)\.(\d+)\b.*)$`)

// readVersion returns the version as git prints it, or a TooOldError.
func (g *Git) readVersion(ctx context.Context) (string, error) {
	output, err := g.Run(ctx, &Command{Args: []string{"version"}})
	if err != nil {
		return "", err
	}

	return checkVersion(string(output))
}

func checkVersion(output string) (string, error) {
	line, _, _ := strings.Cut(output, "\n")

	parts := versionPattern.FindStringSubmatch(line)
	if parts == nil {
		return "", unreadableVersion(line)
	}

	major, majorErr := strconv.Atoi(parts[2])
	minor, minorErr := strconv.Atoi(parts[3])

	if majorErr != nil || minorErr != nil {
		return "", unreadableVersion(line)
	}

	if cmp.Or(cmp.Compare(major, oldestMajor), cmp.Compare(minor, oldestMinor)) < 0 {
		return "", &TooOldError{Found: parts[1]}
	}

	return parts[1], nil
}

func unreadableVersion(line string) error {
	return fmt.Errorf("could not read a version from %q, which `git version` printed. Check that the git on PATH is git %s or newer", line, oldestSupported)
}
