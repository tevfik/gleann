package clientpin

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestPinFromEverySource(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		headers   map[string]string
		allow     []string
		deny      []string
	}{
		{"none", "/x", nil, []string{"alpha", "beta"}, nil},
		{"target header", "/x", map[string]string{TargetHeader: " Alpha "}, []string{"alpha"}, []string{"beta"}},
		{"index header", "/x", map[string]string{IndexHeader: "alpha"}, []string{"alpha"}, []string{"beta"}},
		{"target query", "/x?target=alpha", nil, []string{"alpha"}, []string{"beta"}},
		{"index query", "/x?index=alpha", nil, []string{"alpha"}, []string{"beta"}},
		{"agreeing", "/x?target=alpha", map[string]string{IndexHeader: "ALPHA"}, []string{"alpha"}, []string{"beta"}},
		{"query against header", "/x?target=alpha", map[string]string{IndexHeader: "beta"}, nil, []string{"alpha", "beta"}},
		{"repeated query", "/x?target=alpha&target=beta", nil, nil, []string{"alpha", "beta"}},
	} {
		r := httptest.NewRequest("GET", tc.url, nil)
		for k, v := range tc.headers {
			r.Header.Set(k, v)
		}
		p := FromContext(NewContext(context.Background(), FromRequest(r)))
		for _, n := range tc.allow {
			if !p.Allows(n) {
				t.Errorf("%s: %s refused", tc.name, n)
			}
		}
		for _, n := range tc.deny {
			if p.Allows(n) {
				t.Errorf("%s: %s allowed", tc.name, n)
			}
		}
	}
	r := httptest.NewRequest("POST", "/v1/chat/completions?target=alpha", nil)
	r.Header.Add(TargetHeader, "alpha")
	r.Header.Add(TargetHeader, "beta")
	if _, err := FromRequest(r).Name(); err == nil {
		t.Error("two different target headers name one index")
	}
	r.Header.Set(IndexHeader, "docs,code")
	r.Header.Set(TargetHeader, "alpha")
	if n, err := ExplicitTarget(r).Name(); n != "alpha" || err != nil {
		t.Errorf("ExplicitTarget = %q, %v", n, err)
	}
}
