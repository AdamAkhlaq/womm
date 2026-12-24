package cli

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	t.Parallel()

	module := func(version string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}
	}

	tests := []struct {
		name    string
		release string
		info    *debug.BuildInfo
		want    string
	}{
		{"release build", "v1.2.3", module("(devel)"), "v1.2.3"},
		{"release build wins over the module version", "v1.2.3", module("v0.0.1"), "v1.2.3"},
		{"go install", "", module("v0.4.0"), "v0.4.0"},
		{"local build", "", module("(devel)"), "(development build)"},
		{"no module version", "", module(""), "(development build)"},
		{"no build information", "", nil, "(development build)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := resolveVersion(tt.release, tt.info); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
