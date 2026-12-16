package main

import "testing"

func TestGroupModeRequiresExactAppAndSupportedMode(t *testing.T) {
	for _, args := range [][]string{{"--app-id", "a", "--mode", "mention_only"}, {"--app-id", "a", "--mode", "all"}} {
		a, m, e := parseGroupMode(args)
		if e != nil || a != "a" || m == "" {
			t.Fatal(e)
		}
	}
	for _, args := range [][]string{nil, {"--app-id", "a"}, {"--mode", "all"}, {"--app-id", "a", "--mode", "random"}, {"--app-id", "a", "--mode", "all", "extra"}} {
		if _, _, e := parseGroupMode(args); e == nil {
			t.Fatal("accepted invalid mode", args)
		}
	}
}
