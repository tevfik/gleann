package memory

import "testing"

func TestRankBlocksFoldsTurkishLetters(t *testing.T) {
	blocks := []Block{
		{ID: "1", Content: "KADIKÖY ŞUBESİ IĞDIR deposuna taşındı"},
		{ID: "2", Content: "the rate limiter lives elsewhere"},
	}
	for _, q := range []string{"kadıköy", "KADIKÖY", "kadikoy", "ığdır", "igdir", "şubesi", "İĞDIR", "kadıköy şubesi", "tasindi", "s\u0327ubesi"} {
		got := rankBlocksWith(blocks, q, defaultFloor())
		if len(got) != 1 || got[0].ID != "1" || got[0].Content != blocks[0].Content {
			t.Errorf("%q: %+v, want the first block as it was stored", q, got)
		}
	}
}
