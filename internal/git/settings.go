package git

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Setting is one entry of git's configuration.
type Setting struct {
	Name, Value string
}

// WithSettings returns the same repository with settings of the caller's for
// every command. They win over all configuration files, as a repository's own
// file does, and lose to configuration in the environment and to the settings
// that Bare was given. They travel in the environment, so a secret among them is
// in no argument and no error.
func (r *Repository) WithSettings(settings []Setting) *Repository {
	inherited := map[string]string{}

	for _, variable := range r.git.environment {
		name, value, _ := strings.Cut(variable, "=")
		inherited[name] = value
	}

	// Git has refused every earlier command if this is not a sound number.
	count, _ := strconv.Atoi(inherited["GIT_CONFIG_COUNT"])
	all := slices.Clone(settings)

	for i := range count {
		all = append(all, Setting{
			Name: inherited[fmt.Sprintf("GIT_CONFIG_KEY_%d", i)], Value: inherited[fmt.Sprintf("GIT_CONFIG_VALUE_%d", i)],
		})
	}

	configured := *r.git
	configured.environment = append(slices.Clone(r.git.environment), fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(all)))

	for i, setting := range all {
		configured.environment = append(configured.environment,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, setting.Name), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, setting.Value))
	}

	repository := *r
	repository.git = &configured

	return &repository
}
