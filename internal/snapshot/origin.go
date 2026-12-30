package snapshot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

var listSettings = []string{"config", "--null", "--list"}

type setting struct {
	name, value string
}

// wayToOrigin is how git reaches origin from the project.
type wayToOrigin struct {
	settings []setting
	// hidden is what git may repeat of it and nobody should see.
	hidden []secret
}

// settingsIn returns what listSettings printed, in the order in which git reads
// the settings.
func settingsIn(output []byte) []setting {
	var settings []setting

	for entry := range strings.SplitSeq(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		// A name on its own, with no equals sign, means true.
		name, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			value = "true"
		}

		settings = append(settings, setting{name: name, value: value})
	}

	return settings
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

// wayToOrigin reads the settings with which git reaches origin from the project,
// in the order git reads them there, wherever they come from. Only in the
// project does git know which conditional includes apply.
func (s *Store) wayToOrigin(ctx context.Context) (*wayToOrigin, error) {
	output, err := s.project.Run(ctx, &git.Command{Args: listSettings})
	if err != nil {
		return nil, err
	}

	settings := slices.DeleteFunc(settingsIn(output), func(entry setting) bool { return !isCarried(entry.name) })

	known := slices.Clone(settings)
	for _, name := range secretVariables {
		known = append(known, setting{name: name, value: s.project.Variable(name)})
	}

	return &wayToOrigin{settings: settings, hidden: secretsIn(known)}, nil
}

// objects makes a command in another repository use the objects of the store.
func (s *Store) objects() []string {
	return []string{"GIT_OBJECT_DIRECTORY=" + filepath.Join(s.repository.GitDir, "objects")}
}

// atOrigin runs a git command that contacts origin, in one of womm's own
// repositories. New objects go to the store. The given settings take the place
// of the developer's: all of those are among them, and reading a file again
// would give some twice. Relative paths in them start from the project. An error
// from git is in words that can be printed.
func (s *Store) atOrigin(ctx context.Context, repository *git.Repository, way *wayToOrigin, args ...string) ([]byte, error) {
	environment := append(s.objects(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_PARAMETERS=",
		fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(way.settings)),
	)

	for i, entry := range way.settings {
		environment = append(environment,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, entry.name), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, entry.value))
	}

	output, err := repository.Run(ctx, &git.Command{Dir: s.project.Root, Env: environment, Network: true, Args: args})

	return output, explain(err, way.hidden)
}
