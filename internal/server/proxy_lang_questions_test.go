package server

import "testing"

// The questions users of a chat client ask (2-3 Dec 2026) get the right intro: English ones the rule
// that names English, Turkish ones the Turkish text, everything else the neutral rule; the attached document's card
// and a voice file's note do not count.
func TestPassthroughIntroForDocumentQuestions(t *testing.T) {
	t.Setenv("GLEANN_PROXY_CONTEXT_INTRO", "")
	s := newProxyTestServer(t)
	generic := defaultPassthroughIntro + " " + passthroughLanguageRuleGeneric + "\n\nContext:\n"
	english := defaultPassthroughIntro + " " + passthroughLanguageRuleEN + "\n\nContext:\n"
	card := "<document name=\"scan_en_08.pdf\">\n(This document is long, so it is not included in full.)\nBeginning: " +
		"During heavy rain, the facility planner checks the label printer of the test bench twice per shift.\n</document>\n\n"
	voice := "[Voice file, 3:12, English, 410 words. Its transcript was made by speech recognition.]\n"
	for q, want := range map[string]string{
		"Türk Borçlar Kanunu'na göre genel zamanaşımı süresi kaç yıldır?":                                     passthroughContextTR,
		"Kişisel Verileri Koruma Kurulu kaç üyeden oluşur?":                                                   passthroughContextTR,
		"Gelir vergisi beyannamesi ne zaman verilir?":                                                         generic,
		"Belgeye gore depo gorevlisi hangi okumanin uzerinde hatti durdurur? Kisa yanit ver.":                 passthroughContextTR,
		"How many DMA channels does the RP2040 have?":                                                         english,
		"According to the document, above which reading does the stores clerk stop the line? Answer briefly.": english,
		"Summarize the document in three sentences.":                                                          english,
		"List the main risks of the project.":                                                                 english,
		"Laut Dokument: Ab welchem Messwert hält der Lagerist die Linie an? Antworte kurz.":                   generic,
		"¿Cuál es el valor a partir del cual el almacenista detiene la línea?":                                generic,
		"Wat is de waarde van de sensor in het magazijn?":                                                     generic,
		"Summary?": generic,
		card + "Laut Dokument: Ab welchem Messwert hält der Lagerist die Linie an? Antworte kurz.":                   generic,
		card + "According to the document, above which reading does the stores clerk stop the line? Answer briefly.": english,
		voice + "Fasse die Aufnahme kurz zusammen.":                                                                  generic,
		voice + "Summarize the recording for the team.":                                                              english,
		card: generic,
	} {
		if got := s.passthroughIntro(q); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
}
