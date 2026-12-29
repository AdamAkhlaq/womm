package setupcache

import "testing"

func TestFailsOnPurpose(t *testing.T) {
	t.Parallel()
	t.Error("this branch shows that a failure in the first step hides nothing: do not merge it")
}
