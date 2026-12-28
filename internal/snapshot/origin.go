package snapshot

import (
	"context"
	"fmt"
	"os"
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

type setting struct {
	name, value string
}

// isCarried leaves out the one setting that makes git itself write a file. It
// can be set for a single address, so passing another value would not win.
func isCarried(name string) bool {
	if strings.HasPrefix(name, "http.") && strings.HasSuffix(name, ".savecookies") {
		return false
	}

	return slices.Contains(carriedSettings, name) ||
		slices.ContainsFunc(carriedSections, func(section string) bool { return strings.HasPrefix(name, section) })
}

// originSettings returns the settings with which git reaches origin from the
// project, in the order git reads them there, wherever they come from. Only in
// the project does git know which conditional includes apply.
func (s *Store) originSettings(ctx context.Context) ([]setting, error) {
	output, err := s.project.Run(ctx, &git.Command{Args: []string{"config", "--null", "--list"}})
	if err != nil {
		return nil, err
	}

	var settings []setting

	for entry := range strings.SplitSeq(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		// A name on its own, with no equals sign, means true.
		name, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			value = "true"
		}

		if isCarried(name) {
			settings = append(settings, setting{name: name, value: value})
		}
	}

	return settings, nil
}

// atOrigin runs a git command that contacts origin, in the store but with the
// given settings in place of the developer's. All of them are in the list, and
// reading a file again would give some twice. Relative paths in the settings
// start from the project.
func (s *Store) atOrigin(ctx context.Context, settings []setting, args ...string) ([]byte, error) {
	environment := []string{
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_PARAMETERS=",
		fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(settings)),
	}

	for i, entry := range settings {
		environment = append(environment,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, entry.name), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, entry.value))
	}

	return s.Run(ctx, &git.Command{Dir: s.project.Root, Env: environment, Network: true, Args: args})
}
