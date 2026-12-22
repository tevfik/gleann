package indexing

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// soundTranscript has the form gleann-plugin-sound returns: timestamped
// segments, a rule, then the same words without the stamps.
func soundTranscript(segments int) string {
	var stamped, plain strings.Builder
	for i := range segments {
		s := fmt.Sprintf("Sentence number %d talks about topic %d of the long meeting.", i, i)
		fmt.Fprintf(&stamped, "[%02d:%02d - %02d:%02d] %s\n\n", i/60, i%60, (i+1)/60, (i+1)%60, s)
		plain.WriteString(s + " ")
	}
	return "# Transcription: talk.mp3\n\n" + stamped.String() + "---\n\n" + strings.TrimSpace(plain.String()) + "\n"
}

// A long recording is split into passages by a build and by a sync alike, and
// each sentence is indexed once.
func TestLongTranscriptIsSplit(t *testing.T) {
	const segments = 400
	srv, _ := startPlugin(t, gleann.CapAudioTranscription, nil, func(string) (int, map[string]any) {
		return http.StatusOK, map[string]any{"markdown": soundTranscript(segments)}
	})
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	t.Setenv("GLEANN_MULTIMODAL_MODEL", "")
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	dir := t.TempDir()
	talk := filepath.Join(dir, "talk.mp3")
	writeFile(t, talk, "ID3 fake audio")
	ro := ReadOptions{Multimodal: NewMultimodalProcessor("", "", "", nil), ChunkSize: 512, ChunkOverlap: 50}

	built, _, err := ReadDocuments(context.Background(), dir, ro)
	if err != nil {
		t.Fatal(err)
	}
	synced, _, _, err := readDocumentsForFiles(context.Background(), dir, []string{talk}, ro, newPrinter(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, items := range map[string][]gleann.Item{"build": built, "sync": synced} {
		if len(items) < 5 {
			t.Fatalf("%s: %d passages for a long recording", name, len(items))
		}
		var all strings.Builder
		for _, it := range items {
			if it.Metadata["media_type"] != "audio" || it.Metadata["source"] != "talk.mp3" {
				t.Fatalf("%s: metadata = %v", name, it.Metadata)
			}
			all.WriteString(it.Text + "\n")
		}
		if !strings.Contains(all.String(), "] Sentence number 399 ") {
			t.Errorf("%s: the end of the recording is missing", name)
		}
		// Neighbouring passages overlap, so a few sentences appear twice.
		if n := strings.Count(all.String(), "Sentence number"); n >= 2*segments {
			t.Errorf("%s: %d sentences indexed for %d spoken", name, n, segments)
		}
	}
}

func TestDropRepeatedTranscript(t *testing.T) {
	full := soundTranscript(3)
	if got := dropRepeatedTranscript(full); strings.Contains(got, "---") || strings.Count(got, "Sentence number 1 ") != 1 {
		t.Errorf("the repeated text was kept:\n%s", got)
	}
	speakers := "[00:00 - 00:02] Speaker 1: Hi there.\n\n[00:02 - 00:04] Ada (0.91): At 10:30.\n\n---\n\nHi there. At 10:30.\n"
	if got := dropRepeatedTranscript(speakers); strings.Contains(got, "---") || !strings.Contains(got, "Ada (0.91): At 10:30.") {
		t.Errorf("speakers: got\n%s", got)
	}
	for name, text := range map[string]string{
		"other text after the rule": strings.Replace(full, "---\n", "---\nSummary: ", 1),
		"no segments":               "# T\n\nhello\n---\nhello\n",
		"plain":                     "Transcript: the heron sings at dawn.",
	} {
		if got := dropRepeatedTranscript(text); got != text {
			t.Errorf("%s: text was changed to:\n%s", name, got)
		}
	}
}

// A registered audio plugin must not keep images from a document plugin.
func TestImageReachesDocumentPluginBesideAudioPlugin(t *testing.T) {
	srv, _ := startPlugin(t, gleann.CapDocumentExtraction, []string{".png"}, func(string) (int, map[string]any) {
		return http.StatusOK, map[string]any{"markdown": "# Scan\n\nOCR text of the heron."}
	})
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	t.Setenv("GLEANN_MULTIMODAL_MODEL", "")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "scan.png"), "\x89PNG\x00fake")
	items, _, err := ReadDocuments(context.Background(), dir, ReadOptions{Multimodal: NewMultimodalProcessor("", "", "", nil)})
	if err != nil {
		t.Fatal(err)
	}
	if got := bySource(items)["scan.png"]; !strings.Contains(got, "OCR text") {
		t.Fatalf("the image was not read by the document plugin: %v", bySource(items))
	}
}

// A recording the plugin refuses (damaged, no speech) is skipped by a sync; a
// plugin that fails for another reason stops it.
func TestSyncReadSkipsRefusedRecording(t *testing.T) {
	status := http.StatusUnprocessableEntity
	srv, _ := startPlugin(t, gleann.CapAudioTranscription, nil, func(string) (int, map[string]any) {
		return status, map[string]any{"error": "no speech detected"}
	})
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	t.Setenv("GLEANN_MULTIMODAL_MODEL", "")
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	dir := t.TempDir()
	memo := filepath.Join(dir, "memo.mp3")
	writeFile(t, memo, "ID3 fake audio")
	var stats ReadStats
	ro := ReadOptions{Multimodal: NewMultimodalProcessor("", "", "", nil), SkipDamaged: true, Stats: &stats}
	read := func() error {
		_, _, _, err := readDocumentsForFilesStrict(context.Background(), dir, []string{memo}, ro, newPrinter(nil, nil))
		return err
	}
	if err := read(); err != nil || len(stats.Skipped) != 1 || shortReason(stats.Skipped[0].Err) != "no speech detected" {
		t.Fatalf("err = %v, skipped = %v", err, stats.Skipped)
	}
	status = http.StatusInternalServerError
	if err := read(); err == nil {
		t.Fatal("a failing plugin did not stop the read")
	}
}
