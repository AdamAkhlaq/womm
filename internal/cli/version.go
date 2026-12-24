package cli

import "runtime/debug"

// releaseVersion is empty except in release builds, which set it with
// -ldflags "-X github.com/AdamAkhlaq/womm/internal/cli.releaseVersion=v1.2.3".
var releaseVersion string

func currentVersion() string {
	info, _ := debug.ReadBuildInfo()

	return resolveVersion(releaseVersion, info)
}

func resolveVersion(release string, info *debug.BuildInfo) string {
	if release != "" {
		return release
	}

	if info != nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}

	return "(development build)"
}
