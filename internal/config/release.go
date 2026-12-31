package config

// IsRelease reports whether a version of womm is that of a release, vX.Y.Z or
// X.Y.Z. Any other is a development build. The "requires" setting follows the same
// rule.
func IsRelease(version string) bool {
	_, ok := parseRelease(version)

	return ok
}
