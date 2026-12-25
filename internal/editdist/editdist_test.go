package editdist

import "testing"

func TestDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"", "", 0}, {"a", "", 1}, {"--top-k", "--top-kk", 1}, {"kitten", "sitting", 3}, {"ölçü", "olcu", 3}, {"çay", "çay", 0}} {
		if got := Distance(c.a, c.b); got != c.want {
			t.Errorf("Distance(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestClosest(t *testing.T) {
	names := []string{"ask", "search", "serve"}
	for typed, want := range map[string]string{"serach": "search", "srve": "serve", "zzzzzz": "", "ask": "ask"} {
		if got := Closest(typed, names, 2); got != want {
			t.Errorf("Closest(%q) = %q, want %q", typed, got, want)
		}
	}
}
