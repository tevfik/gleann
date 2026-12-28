package store

import "testing"

func TestReadName(t *testing.T) {
	for _, c := range []struct {
		path             string
		series           string
		year, month, day int
		version          int
	}{
		{"Ev/elektrik faturası 2024-03.pdf", "ev elektrik faturasi", 2024, 3, 0, 0},
		{"Ev/2024/elektrik faturası Mayıs 2024.pdf", "ev elektrik faturasi", 2024, 5, 0, 0},
		{"Ev/2024/Kasım/elektrik faturası.pdf", "ev elektrik faturasi", 2024, 11, 0, 0},
		{"Car/2023/service_8231_14-05-2023.txt", "car service", 2023, 5, 14, 0},
		{"Board/12.2024/minutes 12.2024.docx", "board minutes", 2024, 12, 0, 0},
		{"Statement 14 May 2023.pdf", "statement", 2023, 5, 14, 0},
		{"Statement Mar 2023 (1).pdf", "statement", 2023, 3, 0, 0},
		{"scan20230514.pdf", "scan", 2023, 5, 14, 0},
		{"archive 2020/tax return 2021.pdf", "archive tax return", 2021, 0, 0, 0},
		{"Offers/ACME offer v12.docx", "offers acme offer", 0, 0, 0, 12_000_000},
		{"spec_rev 3.docx", "spec", 0, 0, 0, 3_000_000},
		{"release notes v1.10.md", "release notes", 0, 0, 0, 1_010_000},
		{"release notes v1.9.12.md", "release notes", 0, 0, 0, 1_009_012},
	} {
		d, ok := ReadName(c.path)
		if !ok || d.Series != c.series || d.Year != c.year || d.Month != c.month || d.Day != c.day || d.Version != c.version {
			t.Errorf("ReadName(%q) = %+v, %v", c.path, d, ok)
		}
	}
	for _, path := range []string{"notes.txt", "May I come in.txt", "2023-05.pdf", "flat 3.txt", "", "vacation.txt"} {
		if d, ok := ReadName(path); ok {
			t.Errorf("ReadName(%q) = %+v, want no date", path, d)
		}
	}
	if d, _ := ReadName("flat 03 dues 2024-05.txt"); !d.HasNumber(3) || d.HasNumber(5) {
		t.Errorf("numbers of %+v", d)
	}
}
