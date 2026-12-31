package git

import (
	"slices"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

func TestBaseEnvironment(t *testing.T) {
	t.Parallel()

	for name, kept := range map[string]bool{
		"HOME":          true,
		"SSH_AUTH_SOCK": true,
		"https_proxy":   true,

		"WOMM_GITHUB_TOKEN":   false,
		"WOMM_GITHUB_TOKEN_2": true,

		"GIT_ALLOW_PROTOCOL":              true,
		"GIT_CONFIG_COUNT":                true,
		"GIT_CONFIG_GLOBAL":               true,
		"GIT_CONFIG_KEY_0":                true,
		"GIT_CONFIG_NOSYSTEM":             true,
		"GIT_CONFIG_PARAMETERS":           true,
		"GIT_CONFIG_SYSTEM":               true,
		"GIT_CONFIG_VALUE_0":              true,
		"GIT_DISCOVERY_ACROSS_FILESYSTEM": true,
		"GIT_EXEC_PATH":                   true,
		"GIT_HTTP_PROXY_AUTHMETHOD":       true,
		"GIT_PROTOCOL_FROM_USER":          true,
		"GIT_PROXY_COMMAND":               true,
		"GIT_PROXY_SSL_CERT":              true,
		"GIT_SSH":                         true,
		"GIT_SSH_COMMAND":                 true,
		"GIT_SSH_VARIANT":                 true,
		"GIT_SSL_CAINFO":                  true,

		"GIT_ALTERNATE_OBJECT_DIRECTORIES": false,
		"GIT_AUTHOR_NAME":                  false,
		"GIT_CEILING_DIRECTORIES":          false,
		"GIT_COMMITTER_DATE":               false,
		"GIT_COMMON_DIR":                   false,
		"GIT_CONFIG":                       false,
		"GIT_DIR":                          false,
		"GIT_INDEX_FILE":                   false,
		"GIT_NAMESPACE":                    false,
		"GIT_OBJECT_DIRECTORY":             false,
		"GIT_SHALLOW_FILE":                 false,
		"GIT_SOMETHING_NEW":                false,
		"GIT_TRACE":                        false,
		"GIT_TRACE2_EVENT":                 false,
		"GIT_WORK_TREE":                    false,
	} {
		if got := slices.Contains(baseEnvironment([]string{name + "=inherited"}), name+"=inherited"); got != kept {
			t.Errorf("%s: kept = %t, want %t", name, got, kept)
		}
	}
}

func TestTokensOnlyForTheNetwork(t *testing.T) {
	t.Parallel()

	git := find(t, append(gittest.New(t).Environ(),
		"GH_TOKEN=made-up", "GITHUB_TOKEN=made-up", "WOMM_GITHUB_TOKEN=made-up", "GH_TOKEN_2=made-up", "GITHUB_TOKEN_2=made-up"))

	// The first commands must not change what later ones get.
	for _, network := range []bool{true, false, true} {
		environment := git.prepare(&Command{Network: network}).Env

		for name, want := range map[string]bool{
			"GH_TOKEN": network, "GITHUB_TOKEN": network, "WOMM_GITHUB_TOKEN": false,
			"GH_TOKEN_2": true, "GITHUB_TOKEN_2": true,
		} {
			if got := slices.Contains(environment, name+"=made-up"); got != want {
				t.Errorf("network %t: %s is passed on: %t", network, name, got)
			}
		}
	}
}
