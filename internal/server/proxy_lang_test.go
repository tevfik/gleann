package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDetectQuestionLanguage(t *testing.T) {
	cases := []struct{ name, q, want string }{
		// Turkish by its own letters.
		{"g breve", "Dağıtım nasıl yapılır?", langTurkish},
		{"dotless i", "kırmızı", langTurkish},
		{"s cedilla", "şirket", langTurkish},
		{"capital dotted I", "İSTANBUL", langTurkish},
		{"capital s cedilla", "ŞEHİR", langTurkish},
		{"two of c o u", "Göç ve sürücü", langTurkish},
		{"c o u spread over words", "çocuk gördü", langTurkish},
		// Turkish by words, without any special letter.
		{"nedir", "Kubernetes nedir", langTurkish},
		{"upper case word", "NEDIR BU", langTurkish},
		{"ascii only", "bu sistem icin kurulum", langTurkish},
		{"lutfen", "lutfen anlat", langTurkish},
		// One of c o u alone is not enough (other languages use them).
		{"single u", "Wie gross ist die Uber Flotte", langOther},
		{"single o", "Que tal el cafe de Sao Paulo", langOther},
		// English needs positive evidence.
		{"english question", "What is the deployment process?", langEnglish},
		{"english with her on son", "Tell her what the son did on Monday", langEnglish},
		{"english statement", "Explain how this works and why", langEnglish},
		{"english upper case", "WHAT ARE THE LIMITS?", langEnglish},
		{"one english word", "zebra stripes?", langOther},
		{"english names only", "Alice Bob Carol", langOther},
		{"one stop word", "the zebra", langOther},
		// Contractions: what follows the apostrophe is not a word of its own.
		{"contraction ve", "I've read the report, what does it say about the budget?", langEnglish},
		{"contraction we've", "We've seen what they said", langEnglish},
		{"contraction only", "I've", langOther},
		{"turkish suffix after apostrophe", "Ankara'da hava", langOther},
		// ASCII German and French are not English.
		{"german was will", "Was will der Kunde?", langOther},
		{"german ist", "Was ist das und wie geht es", langOther},
		{"french", "Comment installer la mise a jour du systeme", langOther},
		// Attached content is left out.
		{"english doc, german question", "Was steht im Anhang?\n<document name=\"a.txt\">The report shows what the budget is and where the money goes. Please tell them about it.</document>", langOther},
		{"turkish doc, english question", "What is the deployment process and why?\n<document name=\"a.txt\">Bu belge şirketin kurulum kılavuzudur ve çok uzundur.</document>", langEnglish},
		{"english doc, turkish question", "Kurulum nasıl yapılır?\n<document>What are the steps and where do they go</document>", langTurkish},
		{"turkish doc only", "<document>şirket kılavuzu</document>\nzebra?", langOther},
		{"bracket line", "[file: şirket.txt]\nwhat is the budget and why", langEnglish},
		// Everything else stays generic.
		{"empty", "", langOther},
		{"german two umlauts is taken for turkish", "Wie funktioniert das für größere Dateien", langTurkish},
		{"german no umlauts", "Wie funktioniert das System", langOther},
		{"spanish", "Como funciona el sistema de pagos", langOther},
		{"french accent", "Comment installer la mise à jour", langOther},
		{"english with accent", "What is the best café in the city", langOther},
		{"chinese", "如何安装", langOther},
		{"russian", "Как установить систему", langOther},
		{"digits", "12345 67890", langOther},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := detectQuestionLanguage(c.q); got != c.want {
				t.Errorf("detectQuestionLanguage(%q) = %q, want %q", c.q, got, c.want)
			}
		})
	}
}

func TestPassthroughIntroFollowsQuestionLanguage(t *testing.T) {
	const generic = "Answer in the language of the user's question."
	const en = "Answer in English, the language of the user's question."
	cases := []struct {
		name, q, cfg, env string
		want              string
	}{
		{"turkish", "Kurulum nasıl yapılır?", "", "", passthroughContextTR},
		{"english", "What is the install procedure?", "", "", defaultPassthroughIntro + " " + en + "\n\nContext:\n"},
		{"other", "Wie funktioniert das System", "", "", defaultPassthroughIntro + " " + generic + "\n\nContext:\n"},
		{"empty question", "", "", "", defaultPassthroughIntro + " " + generic + "\n\nContext:\n"},
		{"config wins over turkish, neutral rule", "Kurulum nasıl yapılır?", "Read these notes.", "", "Read these notes. " + generic + "\n\nContext:\n"},
		{"config wins over english", "What is the install procedure?", "Read these notes.", "", "Read these notes. " + en + "\n\nContext:\n"},
		{"env wins", "What is the install procedure?", "From config.", "From env.", "From env. " + en + "\n\nContext:\n"},
		{"config with other language", "Wie funktioniert das System", "Read these notes.", "", "Read these notes. " + generic + "\n\nContext:\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("GLEANN_PROXY_CONTEXT_INTRO", c.env)
			s := newProxyTestServer(t)
			s.config.ProxyContextIntro = c.cfg
			if got := s.passthroughIntro(c.q); got != c.want {
				t.Errorf("intro = %q, want %q", got, c.want)
			}
		})
	}
}

// Only the user's last message decides the language, and without what is attached to it: a long system message, an
// earlier turn or a <document> block in another language does not count.
func TestPassthroughIntroLanguageUsesLastUserQuestionOnly(t *testing.T) {
	t.Setenv("GLEANN_PROXY_CONTEXT_INTRO", "")
	turkishDoc := strings.Repeat("Bu belge şirketin kurulum kılavuzudur ve çok uzundur. ", 20)
	englishDoc := strings.Repeat("What is the process and how does the team handle the review? ", 20)
	const en = "Answer in English, the language of the user's question."
	const generic = "Answer in the language of the user's question."
	cases := []struct {
		name, messages, wantContains, notWant string
	}{
		{"turkish system doc, english question",
			`[{"role":"system","content":` + jsonString(turkishDoc) + `},{"role":"user","content":"What is the deployment process?"}]`, en, "Türkçe"},
		{"english system doc, turkish question",
			`[{"role":"system","content":` + jsonString(englishDoc) + `},{"role":"user","content":"Kurulum nasıl yapılır?"}]`, "Türkçe", "Answer in English"},
		{"turkish earlier turn, german last question",
			`[{"role":"user","content":"Kurulum nasıl yapılır?"},{"role":"assistant","content":"Şöyle."},{"role":"user","content":"Wie funktioniert das System"}]`, generic, "Türkçe"},
		{"part list",
			`[{"role":"user","content":[{"type":"text","text":"What is the deployment process?"}]}]`, en, "Türkçe"},
		{"german question with a long english document",
			`[{"role":"user","content":` + jsonString("Was steht im Anhang?\n<document name=\"a.txt\">"+englishDoc+"</document>") + `}]`, generic, "English, the"},
		{"english question with a long turkish document",
			`[{"role":"user","content":` + jsonString("What is the deployment process and why?\n<document name=\"a.txt\">"+turkishDoc+"</document>") + `}]`, en, "Türkçe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newProxyTestServer(t)
			var msgs []map[string]any
			mustUnmarshal(t, c.messages, &msgs)
			got := s.passthroughIntro(lastUserText(msgs))
			if !strings.Contains(got, c.wantContains) || strings.Contains(got, c.notWant) {
				t.Errorf("intro %q: want %q, not %q", got, c.wantContains, c.notWant)
			}
		})
	}
}

// End to end: the text the upstream receives carries the intro of the question's language, with the context built
// from a real index, whatever an attached system message says.
func TestPassthroughSendsIntroInQuestionLanguage(t *testing.T) {
	t.Setenv("GLEANN_PROXY_CONTEXT_INTRO", "")
	up := &fakeLLM{status: http.StatusOK, body: "data: {}\n\n"}
	ts := httptest.NewServer(up)
	t.Cleanup(ts.Close)
	s, _, _ := newBuildServer(t)
	s.config.ProxyMode = "passthrough"
	s.config.LLMProvider = "openai"
	s.config.OpenAIBaseURL = ts.URL + "/v1"
	s.config.LLMModel = "llm"
	off := false // only the forwarded request reaches the upstream
	s.config.TranslateQuestions = &off
	buildFormat2DocsIndex(t, s, "handbook", map[string]string{
		"zebra.md": "# Zebra\n\nThe zebra has black and white stripes.\n",
	})
	turkishDoc := strings.Repeat("Bu belge şirketin kurulum kılavuzudur. ", 10)
	for _, c := range []struct{ question, want string }{
		{"what are the zebra stripes and why does the zebra have them", defaultPassthroughIntro + " Answer in English, the language of the user's question.\n\nContext:\n[1]"},
		{"zebra çizgileri nedir", passthroughContextTR + "[1]"},
		{"zebra stripes?", defaultPassthroughIntro + " Answer in the language of the user's question.\n\nContext:\n[1]"},
	} {
		up.bodies = nil
		body := `{"model":"gleann/handbook","messages":[{"role":"system","content":` + jsonString(turkishDoc) +
			`},{"role":"user","content":` + jsonString(c.question) + `}]}`
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		if w.Code != http.StatusOK || len(up.bodies) != 1 {
			t.Fatalf("%q: status %d, upstream bodies %d", c.question, w.Code, len(up.bodies))
		}
		var sent struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		mustUnmarshal(t, string(up.bodies[0]), &sent)
		if text := sent.Messages[0].Content; !strings.Contains(text, c.want) {
			t.Errorf("%q: system message lacks %q:\n%s", c.question, c.want, text)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func mustUnmarshal(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatal(err)
	}
}
