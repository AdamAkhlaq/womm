package snapshot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AdamAkhlaq/womm/internal/git"
)

// carriedSettings and carriedSections are the project's settings that decide how
// git reaches origin, in lowercase as git prints them. The decision note on
// fetching the base says why no others are carried over to the store.
var (
	carriedSettings = []string{
		"core.gitproxy",
		"core.sshcommand",
		"remote.origin.proxy",
		"remote.origin.proxyauthmethod",
		"remote.origin.serveroption",
		"remote.origin.uploadpack",
		"remote.origin.url",
		"remote.origin.vcs",
		"ssh.variant",
	}
	carriedSections = []string{"credential.", "http.", "protocol.", "url."}
)

func isCarried(name string) bool {
	return slices.Contains(carriedSettings, name) ||
		slices.ContainsFunc(carriedSections, func(section string) bool { return strings.HasPrefix(name, section) })
}

// reachingOrigin returns the store with the settings that git would use to reach
// origin from the project, and does not find from the store. Those are in the
// project's own files, and in files that the developer's configuration includes
// only for certain projects.
func (s *Store) reachingOrigin(ctx context.Context) (*git.Repository, error) {
	inStore, err := listSettings(ctx, s.repository)
	if err != nil {
		return nil, err
	}

	inProject, err := listSettings(ctx, s.project)
	if err != nil {
		return nil, err
	}

	// A setting that the store reads too must not be there twice: a second header
	// with the same password makes some servers refuse the request.
	known := map[string]bool{}
	for _, setting := range inStore {
		known[setting.origin] = true
	}

	var carried []git.Setting

	for _, setting := range inProject {
		if !known[setting.origin] && isCarried(setting.Name) {
			carried = append(carried, setting.Setting)
		}
	}

	return s.repository.WithSettings(carried), nil
}

type listedSetting struct {
	git.Setting

	// origin is the file or other place that the setting comes from.
	origin string
}

func listSettings(ctx context.Context, repository *git.Repository) ([]listedSetting, error) {
	output, err := repository.Run(ctx, &git.Command{Args: []string{"config", "--null", "--show-origin", "--list"}})
	if err != nil {
		return nil, err
	}

	var settings []listedSetting

	for rest := string(output); rest != ""; {
		origin, after, hasSetting := strings.Cut(rest, "\x00")
		setting, next, ended := strings.Cut(after, "\x00")

		if !hasSetting || !ended {
			return nil, fmt.Errorf("git config printed something womm does not understand: %.200q. Check that the git on PATH is an ordinary git, then try again", origin)
		}

		// A name on its own, with no equals sign, means true.
		name, value, hasValue := strings.Cut(setting, "\n")
		if !hasValue {
			value = "true"
		}

		settings = append(settings, listedSetting{Name: name, Value: value, origin: origin})
		rest = next
	}

	return settings, nil
}
