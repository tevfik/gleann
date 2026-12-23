package gleann

import "testing"

func TestPassageKind(t *testing.T) {
	for source, want := range map[string]string{
		"a.md": "prose", "a.PDF": "prose", "a.csv": "prose", "a.xlsx": "prose", "a.odp": "prose",
		"kayit.mp3": "prose", "tarama.png": "prose", "a.go": "code", "a.json": "code", "Makefile": "code",
	} {
		if got := passageKind(source); got != want {
			t.Errorf("passageKind(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestLanguageOfTablesAndDecomposedText(t *testing.T) {
	for source, text := range map[string]string{
		"subeler.csv": "| KADIKÖY ŞUBESİ |", "toplanti.mp3": "Iğdır şubesi", "nfd.txt": "C\u0327anakkale S\u0327ehitlig\u0306i",
	} {
		if got := itemsLanguage([]Item{{Text: text, Metadata: map[string]any{"source": source}}}); got != "tr" {
			t.Errorf("%s: language %q, want tr", source, got)
		}
	}
}
