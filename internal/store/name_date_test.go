package store

import "testing"

func TestReadName(t *testing.T) {
	for _, c := range []struct {
		path             string
		year, month, day int
		date             string
	}{
		{"Ev/elektrik faturası 2024-03.pdf", 2024, 3, 0, "2024-03-01"},
		{"Ev/2024/elektrik faturası Mayıs 2024.pdf", 2024, 5, 0, "2024-05-01"},
		{"Ev/2024/Kasım/elektrik faturası.pdf", 2024, 11, 0, "2024-11-01"},
		{"Car/2023/service_8231_14-05-2023.txt", 2023, 5, 14, "2023-05-14"},
		{"Board/12.2024/minutes 12.2024.docx", 2024, 12, 0, "2024-12-01"},
		{"Statement 14 May 2023.pdf", 2023, 5, 14, "2023-05-14"},
		{"Statement Mar 2023 (1).pdf", 2023, 3, 0, "2023-03-01"},
		{"scan20230514.pdf", 2023, 5, 14, "2023-05-14"},
		{"archive 2020/tax return 2021.pdf", 2021, 0, 0, ""}, // a year alone is no date of a document
		{"offer v3 2023-05.docx", 2023, 5, 0, "2023-05-01"},
	} {
		d, ok := ReadName(c.path)
		if !ok || d.Year != c.year || d.Month != c.month || d.Day != c.day {
			t.Errorf("ReadName(%q) = %+v, %v", c.path, d, ok)
		}
		if date, ok := NameDate(c.path); date != c.date || ok != (c.date != "") {
			t.Errorf("NameDate(%q) = %q, %v, want %q", c.path, date, ok, c.date)
		}
	}
	for _, path := range []string{"notes.txt", "May I come in.txt", "2023-05.pdf", "flat 3.txt", "", "vacation.txt", "Offers/ACME offer v12.docx"} {
		if d, ok := ReadName(path); ok {
			t.Errorf("ReadName(%q) = %+v, want no date with words", path, d)
		}
	}
	// A name that is nothing but a date still dates its document; a day that no
	// month has does not.
	for path, want := range map[string]string{"2023-05.pdf": "2023-05-01", "2023-02-31 notes.txt": "", "notes.txt": ""} {
		if date, _ := NameDate(path); date != want {
			t.Errorf("NameDate(%q) = %q, want %q", path, date, want)
		}
	}
}
