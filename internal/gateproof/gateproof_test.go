package gateproof

import "testing"

func TestMergeGateRefusesAFailingCheck(t *testing.T) {
	t.Fatal("deliberate failure: this pull request must never merge")
}
