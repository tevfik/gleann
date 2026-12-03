package gleann

import (
	"reflect"
	"testing"
)

func TestCheckProxyResponseHeader(t *testing.T) {
	ok := []string{"X-Upstream-Budget", "x-upstream-budget", "X-Timing", "Retry-After", "Etag"}
	bad := []string{"Connection", "keep-alive", "Transfer-Encoding", "Upgrade", "Proxy-Authenticate", "proxy-foo", "TE", "Trailer",
		"Set-Cookie", "set-cookie", "Content-Length", "Access-Control-Allow-Origin", "access-control-x", "X-Gleann-Sources", "x-gleann-skipped-indexes", "WWW-Authenticate",
		"", "bad name", "x:y", "x\r\ny"}
	for _, h := range ok {
		if err := CheckProxyResponseHeader(h); err != nil {
			t.Errorf("%q refused: %v", h, err)
		}
	}
	for _, h := range bad {
		if err := CheckProxyResponseHeader(h); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestProxyResponseHeaders(t *testing.T) {
	names, refused := ProxyResponseHeaders("", []string{"x-a", "X-A", "Set-Cookie", "x-b", "content-type", "x-request-id"})
	if want := []string{"X-A", "X-B"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if _, ok := refused["Set-Cookie"]; !ok || len(refused) != 1 {
		t.Errorf("refused = %v", refused)
	}
	// The environment replaces the key when it names a header, and is ignored when blank.
	if names, _ := ProxyResponseHeaders("x-env , Connection", []string{"x-cfg"}); !reflect.DeepEqual(names, []string{"X-Env"}) {
		t.Errorf("env names = %v", names)
	}
	if names, _ := ProxyResponseHeaders(" , ", []string{"x-cfg"}); !reflect.DeepEqual(names, []string{"X-Cfg"}) {
		t.Errorf("blank env names = %v", names)
	}
}
