package mcp

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Under GLEANN_TAGS a new index gets the tag its client is restricted to;
// without it the client could not see what it has just built. With several
// allowed tags nothing says which one is meant, so the tool refuses.
func TestCreatingToolsTagNewIndexes(t *testing.T) {
	for tool, args := range createCalls(t) {
		t.Run(tool, func(t *testing.T) {
			srv := newUploadMCPServer(t, 0, "")
			t.Setenv("GLEANN_TAGS", "team,shared")
			res := callParityTool(t, srv, tool, args)
			if !res.IsError || !strings.Contains(extractText(res), "several tags") {
				t.Errorf("several tags: error=%v %q", res.IsError, extractText(res))
			}
			if left, _ := os.ReadDir(srv.config.IndexDir); len(left) != 0 {
				t.Errorf("the refused call left %v", left)
			}

			t.Setenv("GLEANN_TAGS", " @team ")
			if res := callParityTool(t, srv, tool, args); res.IsError {
				t.Fatalf("one tag: %s", extractText(res))
			}
			m, err := gleann.GetIndexMeta(srv.config.IndexDir, "x")
			if err != nil || !slices.Equal(m.Tags, []string{"team"}) {
				t.Fatalf("meta = %+v, %v, want the tag team", m, err)
			}
			if _, err := srv.authorizeIndex(context.Background(), "x"); err != nil {
				t.Errorf("the client cannot use its own index: %v", err)
			}
		})
	}
}
