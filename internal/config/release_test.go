package config

import "testing"

func TestIsRelease(t *testing.T) {
	t.Parallel()

	for version, want := range map[string]bool{
		"v1.2.3": true, "0.1.0": true,
		"": false, "(devel)": false, "v1.2": false, "v1.2.3-rc.1": false, "v1.2.3+dirty": false, "v0.0.0-20261231000000-0123456789ab": false,
	} {
		if got := IsRelease(version); got != want {
			t.Errorf("%q: %t, want %t", version, got, want)
		}
	}
}
