//go:build treesitter

package indexer

import (
	"fmt"
	"strings"
	"testing"
)

func TestTSOversizedFunctionKeepsOutgoingCalls(t *testing.T) {
	var b strings.Builder
	b.WriteString("def helper():\n    return 1\n\n")
	b.WriteString("def big_func():\n")
	b.WriteString("    x = helper()\n")
	for i := 0; i < 90; i++ {
		fmt.Fprintf(&b, "    x += %d  # padding line to exceed max chunk size\n", i)
	}
	b.WriteString("    return x\n")

	_, edges := tsExtract(t, "big.py", b.String())
	found := false
	for _, e := range edges {
		if e == "big_func -> helper" {
			found = true
			break
		}
		if strings.Contains(e, "_part") {
			t.Fatalf("unexpected split-chunk caller in edge: %q", e)
		}
	}
	if !found {
		t.Fatalf("expected edge 'big_func -> helper', got: %v", edges)
	}
}
