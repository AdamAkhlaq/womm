package main

import "testing"

func TestFailsOnPurpose(t *testing.T) {
	t.Parallel()
	t.Error("this test fails on purpose")
}
