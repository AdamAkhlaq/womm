package git

import (
	"slices"
	"strings"
)

// keptVariables are the only inherited variables starting with GIT_ that git
// sees. They carry the developer's configuration, credentials and network
// settings. Everything else is dropped, so a variable that points git at another
// repository has no effect, including one that a future git adds.
var keptVariables = []string{
	"GIT_ALLOW_PROTOCOL",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_NOSYSTEM",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_SYSTEM",
	"GIT_DISCOVERY_ACROSS_FILESYSTEM",
	"GIT_EXEC_PATH",
	"GIT_PROTOCOL_FROM_USER",
	"GIT_PROXY_COMMAND",
	"GIT_SSH",
	"GIT_SSH_COMMAND",
	"GIT_SSH_VARIANT",
}

var keptPrefixes = []string{
	"GIT_CONFIG_KEY_",
	"GIT_CONFIG_VALUE_",
	"GIT_HTTP_",
	"GIT_PROXY_SSL_",
	"GIT_SSL_",
}

// ownToken is for womm's calls to GitHub. Git uses the developer's own credentials.
const ownToken = "WOMM_GITHUB_TOKEN" //nolint:gosec // The name of a variable, not a token.

// loginTokens are for a credential helper, such as that of the GitHub CLI. Git asks one
// only to contact a remote. Filters and whatever else git starts get no token.
var loginTokens = []string{"GH_TOKEN", "GITHUB_TOKEN"}

// fixedVariables are given to every command. The decision note on git plumbing
// explains each one.
var fixedVariables = []string{
	"GIT_TERMINAL_PROMPT=0",
	// Set but empty, which stops git from falling back to core.askPass and
	// SSH_ASKPASS. Leaving it out would not.
	"GIT_ASKPASS=",
	"SSH_ASKPASS=false",
	"SSH_ASKPASS_REQUIRE=force",
	"GCM_INTERACTIVE=never",

	"GIT_PAGER=cat",
	"GIT_EDITOR=false",
	"GIT_SEQUENCE_EDITOR=false",

	"GIT_OPTIONAL_LOCKS=0",
	"GIT_NO_LAZY_FETCH=1",

	"GIT_NO_REPLACE_OBJECTS=1",
	// An empty path is a file that is never there.
	"GIT_GRAFT_FILE=",

	"LC_ALL=C",
}

// fixedConfig closes the gaps that no variable covers: `git diff` rewrites the
// index whatever GIT_OPTIONAL_LOCKS says, and a file system monitor is a
// background process that keeps its files in the git directory.
var fixedConfig = []string{
	"-c", "diff.autoRefreshIndex=false",
	"-c", "core.fsmonitor=false",
}

func baseEnvironment(inherited []string) []string {
	kept := make([]string, 0, len(inherited)+len(fixedVariables))

	for _, variable := range inherited {
		if name, _, _ := strings.Cut(variable, "="); name != ownToken && (!strings.HasPrefix(name, "GIT_") || isKept(name)) {
			kept = append(kept, variable)
		}
	}

	return append(kept, fixedVariables...)
}

func withoutLoginTokens(environment []string) []string {
	return slices.DeleteFunc(environment, func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")

		return slices.Contains(loginTokens, name)
	})
}

func isKept(name string) bool {
	return slices.Contains(keptVariables, name) ||
		slices.ContainsFunc(keptPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}
