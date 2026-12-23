package walker

import "testing"

func TestSniffUTF16Text(t *testing.T) {
	text := []byte("\xff\xfep\x00a\x00c\x00k\x00a\x00g\x00e\x00 \x00x\x00\n\x00")
	for _, data := range [][]byte{text, text[:len(text)-1]} { // a sample may end inside a letter
		if s := SniffBytes("a.go", data); s.IsBinary || s.Category != CategoryCode {
			t.Errorf("%+v", s)
		}
	}
	if s := SniffBytes("a.dat", []byte("\xff\xfe\x00\x00\x01\x00\x00\x00")); !s.IsBinary {
		t.Errorf("binary data with the same first bytes: %+v", s)
	}
}
