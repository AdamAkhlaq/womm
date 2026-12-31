package git

import (
	"slices"
	"testing"
)

func TestBaseEnvironment(t *testing.T) {
	t.Parallel()

	for name, kept := range map[string]bool{
		"HOME":          true,
		"SSH_AUTH_SOCK": true,
		"https_proxy":   true,

		// A credential helper can need the first two.
		"GH_TOKEN":          true,
		"GITHUB_TOKEN":      true,
		"WOMM_GITHUB_TOKEN": false,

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
