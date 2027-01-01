package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A document that is uploaded today is not of today: the model reads the date in the header of a passage, and took
// the minute of the upload for the date of a contract. An upload has the date that the document or its name states,
// or none.
func TestUploadIsNotDatedByItsUpload(t *testing.T) {
	up := &fakeLLM{status: http.StatusOK, body: "data: {}\n\n"}
	llm := httptest.NewServer(up)
	t.Cleanup(llm.Close)
	s, h, _ := newBuildServer(t)
	s.config.ProxyMode, s.config.LLMProvider, s.config.OpenAIBaseURL, s.config.LLMModel = "passthrough", "openai", llm.URL+"/v1", "llm"
	off := false
	s.config.TranslateQuestions = &off
	for _, tc := range []struct{ index, file, text, header string }{
		{"plain", "contract.md", "# Rental agreement\n\nThe rent is 40,000 a month.\n", "(source: contract.md)"},
		{"named", "Rent 2026-01-31.md", "# Rental agreement\n\nThe rent is 40,000 a month.\n", "(source: Rent 2026-01-31.md, dated 2026-01-31)"},
		{"mail", "rent.eml", "From: a@example.com\r\nTo: b@example.com\r\nSubject: Rent\r\nDate: Tue, 03 Nov 2026 09:30:00 +0300\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nThe rent is 40,000 a month now.\r\n",
			"(source: rent.eml, dated 2026-11-03"},
	} {
		if w := doUpload(t, h, tc.index, tc.file, tc.text); w.Code != http.StatusOK {
			t.Fatalf("%s: upload %d %s", tc.file, w.Code, w.Body)
		}
		up.mu.Lock()
		up.bodies = nil
		up.mu.Unlock()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gleann/`+tc.index+`","messages":[{"role":"user","content":"How much is the rent?"}]}`))
		if h.ServeHTTP(httptest.NewRecorder(), req); len(up.bodies) != 1 || !strings.Contains(string(up.bodies[0]), tc.header) {
			t.Errorf("%s: the model got %s, want a passage under %q", tc.file, up.bodies, tc.header)
		}
		// A search by date is no error, also when no date is known: the document is of no time, and the last by date.
		for query, found := range map[string]bool{`"date_from":"2026-01","date_to":"2026-12"`: tc.index != "plain", `"order":"newest"`: true} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/indexes/"+tc.index+"/search", strings.NewReader(`{"query":"rent",`+query+`}`)))
			if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "40,000") != found {
				t.Errorf("%s, %s: %d %s, want it found: %v", tc.file, query, w.Code, w.Body, found)
			}
		}
	}
}
