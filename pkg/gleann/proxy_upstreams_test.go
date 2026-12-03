package gleann

import (
	"strings"
	"testing"
)

func TestCanonicalUpstreamAccepts(t *testing.T) {
	for in, want := range map[string]string{
		"http://10.0.0.20:9998":          "http://10.0.0.20:9998",
		"  HTTP://Host-2.Example:9998/ ": "http://host-2.example:9998",
		"http://10.0.0.20:9998/v1":       "http://10.0.0.20:9998",
		"http://10.0.0.20:9998/v1/":      "http://10.0.0.20:9998",
		"http://h:09998":                 "http://h:9998",
		"http://h:80":                    "http://h",
		"https://h:443/":                 "https://h",
		"http://h:443":                   "http://h:443",
		"https://h:8443":                 "https://h:8443",
		"https://h:80":                   "https://h:80",
		"http://h:":                      "http://h",
		"http://[FE80::1]:9998":          "http://[fe80::1]:9998",
		"http://[FE80:0:0::1]":           "http://[fe80::1]",
		"http://[::1]":                   "http://[::1]",
		"http://[::ffff:10.0.0.1]":       "http://[::ffff:10.0.0.1]",
		"http://example.com.":            "http://example.com",
		"http://xn--bcher-kva.example":   "http://xn--bcher-kva.example",
		"http://upstream_a:8080":         "http://upstream_a:8080",
		"http://3com:8080":               "http://3com:8080",
		"http://10.0.0.20.example:1":     "http://10.0.0.20.example:1",
		"http://localhost:8080/":         "http://localhost:8080",
	} {
		got, err := CanonicalUpstream(in)
		if err != nil || got != want {
			t.Errorf("CanonicalUpstream(%q) = %q, %v; want %q", in, got, err, want)
		}
		again, err := CanonicalUpstream(got)
		if err != nil || again != got {
			t.Errorf("not idempotent for %q: %q, %v", got, again, err)
		}
	}
}

func TestCanonicalUpstreamRefuses(t *testing.T) {
	for _, in := range []string{
		"", "   ", "10.0.0.20:9998", "host:9998", "ftp://h", "file:///etc/passwd", "gopher://h", "http:opaque", "http:///x",
		"http://:9998", "http://user:pw@h", "http://user@h", "http://@h", "http://h?x=1", "http://h/?", "http://h#f",
		"http://h/#", "http://h:1?@evil", "http://h:1#@evil", "http://h:1\\@evil", "http://h/api", "http://h/v1/chat/completions",
		"http://h//", "http://h//v1", "http://h/v1/..", "http://h/.", "http://h/%76%31", "http://h:0", "http://h:70000",
		"http://h:+80", "http://h:-80", "http://h:8a", "http://bücher.example", "http://[fe80::1%25eth0]", "http://[fe80::1%eth0]",
		"http://h\t", "http://h\x00", "http://h x", "http://h\nHost: evil",
		"http://127.1", "http://0x7f.0.0.1", "http://2130706433", "http://010.0.0.1", "http://1.2.3", "http://0x7f",
		"http://[::1", "http://[10.0.0.1]", "http://h..example", "http://.h", "http://h!", "http://h,i", "http://*",
		"http://h%41", "http://[zz::1]", "http://./", "http://" + strings.Repeat("a", 64) + ".example",
	} {
		if got, err := CanonicalUpstream(in); err == nil {
			t.Errorf("CanonicalUpstream(%q) = %q; want an error", in, got)
		} else if in != "" && strings.TrimSpace(in) != "" && strings.Contains(err.Error(), in) {
			t.Errorf("the error for %q repeats the value: %v", in, err)
		}
	}
}

func FuzzCanonicalUpstream(f *testing.F) {
	for _, s := range []string{"http://h:80", "https://[::1]:443/v1", "http://a@b", "http://h/%76%31", "x", "http://[fe80::1%25e]", "http://0x7f.1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := CanonicalUpstream(in)
		if err != nil {
			return
		}
		if strings.ContainsAny(got, "@?# \\") || strings.Count(got, "/") != 2 {
			t.Fatalf("canonical form %q of %q has userinfo, query, fragment or a path", got, in)
		}
		again, err := CanonicalUpstream(got)
		if err != nil || again != got {
			t.Fatalf("not idempotent: %q -> %q -> %q, %v", in, got, again, err)
		}
	})
}

func TestNormalizeProxyUpstreams(t *testing.T) {
	got, err := NormalizeProxyUpstreams([]string{" HTTP://A:80/ ", "http://a", "", "http://b:8080/v1"})
	if err != nil || strings.Join(got, ",") != "http://a,http://b:8080" {
		t.Fatalf("got %v, %v", got, err)
	}
	_, err = NormalizeProxyUpstreams([]string{"http://a", "http://user:secretpw@b"})
	if err == nil || strings.Contains(err.Error(), "secretpw") || !strings.Contains(err.Error(), "http://b") {
		t.Fatalf("a bad entry must be named without its password: %v", err)
	}
	for _, in := range []string{"http://sk-SECRETTOKEN@host:1", "http://h:1/?api_key=SECRET", "http://h/SECRETPATH", "http://h:1/#SECRETFRAG", "http://u:SECRETPW@h/p?q#f"} {
		_, err := NormalizeProxyUpstreams([]string{in})
		if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(RedactUpstream(in), "SECRET") {
			t.Errorf("%q: refused entry echoed: %v / %s", in, err, RedactUpstream(in))
		}
	}
	if got := RedactUpstream("http://sk-T@Host:1/p?q#f"); got != "http://Host:1" {
		t.Errorf("RedactUpstream = %q", got)
	}
	var many []string
	for i := 0; i <= MaxProxyUpstreams; i++ {
		many = append(many, "http://h"+strings.Repeat("a", i%5)+"-"+string(rune('a'+i%26))+strings.Repeat("b", i/26)+":1")
	}
	if _, err := NormalizeProxyUpstreams(many); err == nil {
		t.Fatalf("%d entries must be refused", len(many))
	}
}

func TestProxyUpstreamsEnvReplacesConfig(t *testing.T) {
	cfg := []string{"http://cfg-a:1", "bad value", "http://u:pw@cfg-b"}
	allowed, refused := ProxyUpstreams("", cfg)
	if strings.Join(allowed, ",") != "http://cfg-a:1" || len(refused) != 2 {
		t.Fatalf("config list: %v, %v", allowed, refused)
	}
	for k := range refused {
		if strings.Contains(k, "pw@") || strings.Contains(k, ":pw") {
			t.Fatalf("refused key leaks a password: %q", k)
		}
	}
	allowed, refused = ProxyUpstreams(" http://env-a:2 , http://env-a:2,HTTP://env-b ", cfg)
	if strings.Join(allowed, ",") != "http://env-a:2,http://env-b" || refused != nil {
		t.Fatalf("env list: %v, %v", allowed, refused)
	}
	allowed, _ = ProxyUpstreams(" , ", cfg)
	if len(allowed) != 1 {
		t.Fatalf("an empty env keeps the config list: %v", allowed)
	}
}
