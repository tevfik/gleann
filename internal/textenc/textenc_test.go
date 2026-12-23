package textenc

import "testing"

func TestDecode(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"utf-8", "Iğdır üzümü", "Iğdır üzümü"},
		{"utf-8 mark", "\xef\xbb\xbfşehir", "şehir"},
		{"utf-16le", "\xff\xfe\x5f\x01e\x00", "şe"},
		{"utf-16be", "\xfe\xff\x01\x5f\x00e", "şe"},
		{"windows-1254", "\xddstanbul \xe7ar\xfe\xfds\xfd", "İstanbul çarşısı"},
		{"one damaged byte", "Iğdır \xff üzümü", "Iğdır \xff üzümü"},
		{"empty", "", ""},
	} {
		if got := Decode([]byte(tc.in)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	html := []byte("<meta charset=\"windows-1251\">\xcf\xf0")
	if got := DecodeAs(html, HTMLCharset(html)); got != "<meta charset=\"windows-1251\">Пр" {
		t.Errorf("declared encoding: %q", got)
	}
	t.Setenv(EnvName, "windows-1251")
	if got := Decode([]byte("\xcf\xf0")); got != "Пр" {
		t.Errorf("%s ignored: %q", EnvName, got)
	}
}
