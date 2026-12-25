package textenc

import (
	"strings"
	"testing"
)

func TestWithoutBase64(t *testing.T) {
	long := strings.Repeat("iVBORw0K", 100) + "=="
	for in, want := range map[string]string{
		"no data here": "no data here",
		"![x](data:image/png;base64," + long + ") after\nnext":            "![x](data:image/png;base64,…) after\nnext",
		"url(data:a;base64," + long + ") url(data:b;base64," + long + ")": "url(data:a;base64,…) url(data:b;base64,…)",
		"short data:text/plain;base64,SGVsbG8= stays":                     "short data:text/plain;base64,SGVsbG8= stays",
		"data:a;base64,SGVsbG8= then data:b;base64," + long:               "data:a;base64,SGVsbG8= then data:b;base64,…",
		"ends with ;base64,": "ends with ;base64,",
	} {
		if got := WithoutBase64(in); got != want {
			t.Errorf("WithoutBase64(%.60q) = %q, want %q", in, got, want)
		}
	}
}
