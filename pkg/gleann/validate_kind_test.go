package gleann

import "testing"

func TestValidateKind(t *testing.T) {
	for _, k := range []string{"", "all", "code", "docs"} {
		if err := ValidateKind(k); err != nil {
			t.Errorf("%q: %v", k, err)
		}
	}
	for _, k := range []string{"audio", "doc", "Docs", " code"} {
		if ValidateKind(k) == nil {
			t.Errorf("%q was accepted", k)
		}
	}
}
