package config

import "testing"

func TestExplicitZeroDisablesBuildTimeout(t *testing.T) {
	for raw, want := range map[string]int{"": 20, "0": 0, " 0 ": 0, "-1": 20, "5": 5, "x": 20} {
		t.Setenv("FORGE_BUILD_TIMEOUT_MINUTES", raw)
		if got := getenvIntOrOff("FORGE_BUILD_TIMEOUT_MINUTES", 20); got != want {
			t.Fatalf("%q = %d, want %d", raw, got, want)
		}
	}
}
