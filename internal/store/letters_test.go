package store

import (
	"context"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestTurkishLetters(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	an := analysis.New("tr")
	var texts []string
	for _, text := range []string{
		"Sağlık sigortası poliçesi yenilendi",
		"Şirket görevi: güncellenen İlan ve ön ödeme, on kişi",
		"Ön büro, ön kapı",
		"Küçüğü kaçırmak zor; yıldan yıla yapmak, anlatmak",
		"Hasan Demir tahsilat makbuzu, saat onda",
	} {
		texts = append(texts, an.TokenString(text, analysis.KindProse))
	}
	applyTexts(t, s, "a.txt", texts)
	for typed, want := range map[string]string{
		"saglik":           "sağlık",
		"Saglik":           "Sağlık",
		"SAGLIK":           "SAĞLIK",
		"ilan":             "ilan",
		"ILAN":             "İLAN",
		"on":               "ön", // in more passages than "on"
		"guncel":           "güncel",
		"kacirdi":          "kaçırdı",
		"kacirmistir":      "kaçırmıştır",
		"yildaki":          "yıldaki",
		"anlatiyor":        "anlatıyor",
		"anlatabilir":      "anlatabilir",
		"sirketci":         "şirketçi",
		"goreviyle":        "göreviyle",
		"kac":              "kaç", // in no passage
		"hasan":            "hasan",
		"sirketing":        "sirketing", // no Turkish ending
		"bicycle":          "bicycle",
		"sağlik":           "sağlik", // has a Turkish letter
		"b2":               "b2",
		"c":                "c",
		"":                 "",
		"icicicicicicicic": "icicicicicicicic",
	} {
		if got, err := s.TurkishLetters(ctx, typed); err != nil || got != want {
			t.Errorf("TurkishLetters(%q) = %q, %v; want %q", typed, got, err, want)
		}
	}
	s.Close()
	if got, err := s.TurkishLetters(ctx, "saglik"); err == nil || got != "saglik" {
		t.Errorf("closed store: %q, %v", got, err)
	}
}
