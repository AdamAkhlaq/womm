package config

// IsRepo reports whether a text can be the owner and name of a repository on
// GitHub, such as "octo/app". The "repo" setting follows the same rule.
func IsRepo(text string) bool {
	return isRepo(text)
}
