package gleann

import "testing"

func TestFormatScore(t *testing.T) {
	cases := []struct {
		in   float32
		want string
	}{
		{0, "0.0000"},
		{1.6268964e-6, "1.63e-06"},
		{0.00009, "9.00e-05"},
		{0.0001, "0.0001"},
		{5.5921, "5.5921"},
		{0.85, "0.8500"},
	}
	for _, tc := range cases {
		if got := FormatScore(tc.in); got != tc.want {
			t.Errorf("FormatScore(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
