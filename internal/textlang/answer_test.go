package textlang

import "testing"

func TestAnswerLanguage(t *testing.T) {
	const tr, en, neutral = "Turkish, the language of the question", "English, the language of the question", "the language of the question"
	for question, want := range map[string]string{
		"":                                  neutral,
		"Kira sözleşmesi ne zaman bitiyor?": tr,
		"When does the lease end?":          en,
		"Wann endet der Mietvertrag?":       neutral,
		"panic: index out of range\n\nBu hata neden oluyor?":                       tr,
		"Bu hata neden oluyor?\r\n\r\ngoroutine 1 [running]":                       tr,
		"Toplantı yarın saat onda başlayacak.\n\nWhat does the text say about it?": neutral,
	} {
		if got := AnswerLanguage(question); got != want {
			t.Errorf("AnswerLanguage(%q) = %q, want %q", question, got, want)
		}
	}
}

func TestDetect(t *testing.T) {
	for text, want := range map[string]string{
		"Çözüm önerisi":              Turkish,
		"ISIK neden kapali":          Turkish,
		"Kâr payı ödemesi ne zaman?": Turkish,
		"Hâkim görüşü":               Turkish,
		"büyük ölçek":                Turkish,
		"What are the costs?":        English,
		"costs":                      Other,
		"Wie können wir die Gebühr für den Schlüssel ändern?": Other,
		"Müssen Schüler üben?":                                Other,
		"Où est la leçon de français reçue?":                  Other,
		"Como é a função da redução?":                         Other,
		"Hur många gör det för övrigt?":                       Other,
	} {
		if got := Detect(text); got != want {
			t.Errorf("Detect(%q) = %q, want %q", text, got, want)
		}
	}
}
