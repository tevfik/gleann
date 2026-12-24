package server

import (
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"testing"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/pkg/gleann"
)

// The status endpoints show a restricted client its own indexes only, and
// everything to a client without a restriction.
func TestStatusFollowsIndexAccess(t *testing.T) {
	nop := func(func(float64, string)) error { return nil }
	for _, c := range []struct {
		name, tags string
		headers    map[string]string
		restricted bool
	}{
		{"tags", "team", nil, true},
		{"pin", "", map[string]string{"X-Gleann-Target": "mine"}, true},
		{"unrestricted", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := restrictedFixture(t)
			t.Setenv("GLEANN_TAGS", c.tags)
			s.logBuffer = NewLogBuffer(10)
			log.New(s.logBuffer, "", 0).Print("Building index 'secret'")
			if s.bgManager == nil {
				s.bgManager = background.NewManager(1)
				t.Cleanup(s.bgManager.Stop)
			}
			ids := map[string]string{
				"mine":   s.bgManager.SubmitFor("mine", background.TaskTypeAutoIndex, nop),
				"secret": s.bgManager.SubmitFor("secret", background.TaskTypeReIndex, nop),
				"":       s.bgManager.Submit(background.TaskTypeCustom, nop),
			}
			mux := s.buildMux()

			var list struct{ Tasks []background.Task }
			must(t, json.Unmarshal(tenantReq(mux, "GET", "/api/tasks", "", c.headers).Body.Bytes(), &list))
			var got []string
			for _, task := range list.Tasks {
				got = append(got, task.Index)
			}
			slices.Sort(got)
			want, code, indexes := []string{"", "mine", "secret"}, http.StatusOK, 3
			if c.restricted {
				want, code, indexes = []string{"", "mine"}, http.StatusNotFound, 1
			}
			if !slices.Equal(got, want) {
				t.Errorf("tasks of %q, want %q", got, want)
			}
			if w := tenantReq(mux, "GET", "/api/tasks/"+ids["secret"], "", c.headers); w.Code != code {
				t.Errorf("task of another index: %d %s", w.Code, w.Body)
			}
			if w := tenantReq(mux, "GET", "/api/tasks/"+ids["mine"], "", c.headers); w.Code != http.StatusOK {
				t.Errorf("task of the own index: %d %s", w.Code, w.Body)
			}

			var rep gleann.StorageReport
			must(t, json.Unmarshal(tenantReq(mux, "GET", "/api/storage", "", c.headers).Body.Bytes(), &rep))
			if rep.Indexes != indexes || rep.Bytes == 0 || (rep.DataDir == "") != c.restricted {
				t.Errorf("storage: %+v", rep)
			}

			code = http.StatusOK
			if c.restricted {
				code = http.StatusForbidden
			}
			if w := tenantReq(mux, "GET", "/api/logs", "", c.headers); w.Code != code {
				t.Errorf("logs: %d %s", w.Code, w.Body)
			}
		})
	}
}
