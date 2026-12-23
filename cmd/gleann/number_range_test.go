package main

import "testing"

func TestNumberFlagsOutOfRangeAreRefused(t *testing.T) {
	old := exitFunc
	t.Cleanup(func() { exitFunc = old })
	for _, tc := range []struct {
		flag, val string
		refused   bool
	}{
		{"--top-k", "-3", true}, {"--top-k", "0", false}, {"--top-k", "5", false},
		{"--chunk-size", "-1", true}, {"--chunk-overlap", "0", false},
		{"--hybrid", "1.5", true}, {"--hybrid", "-0.1", true}, {"--hybrid", "0", false}, {"--hybrid", "1", false},
	} {
		code := 0
		exitFunc = func(c int) { code = c }
		getConfig([]string{tc.flag, tc.val})
		if refused := code == 2; refused != tc.refused {
			t.Errorf("%s %s: exit code %d, refused want %v", tc.flag, tc.val, code, tc.refused)
		}
	}
}
