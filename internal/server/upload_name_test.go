package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Windows allows names of 255 letters; with letters outside ASCII they are longer than the 255 bytes that Linux takes,
// and the upload failed with "failed to save file".
func TestUploadWithALongName(t *testing.T) {
	_, h, _ := newBuildServer(t)
	w := doUpload(t, h, "up", strings.Repeat("Ü", 200)+".txt", "The heron sings at dawn.")
	var got map[string]string
	if _ = json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || got["file"] != strings.Repeat("Ü", 125)+".txt" {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
}
