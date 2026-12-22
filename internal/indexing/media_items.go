package indexing

import (
	"regexp"
	"strings"

	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/modules/chunking"
	"github.com/tevfik/gleann/pkg/gleann"
)

// mediaItems splits the text of a media file (a transcript, a description of
// an image or video) into passages. An embedding model reads only the first
// few hundred tokens of a passage, so a long recording kept as one passage
// could be found by its opening minutes only.
func mediaItems(text, relPath string, mt multimodal.MediaType, splitter *chunking.SentenceSplitter) []gleann.Item {
	if mt == multimodal.MediaTypeAudio {
		text = dropRepeatedTranscript(text)
	}
	chunks := splitter.Chunk(text)
	if len(chunks) == 0 {
		chunks = []string{text}
	}
	items := make([]gleann.Item, 0, len(chunks))
	for i, c := range chunks {
		md := map[string]any{
			"source":     relPath,
			"extractor":  "multimodal",
			"media_type": mediaTypeName(mt),
		}
		if len(chunks) > 1 {
			md["chunk_index"], md["total_chunks"] = i, len(chunks)
		}
		items = append(items, gleann.Item{Text: c, Metadata: md})
	}
	return items
}

var segmentLine = regexp.MustCompile(`(?m)^\[[0-9:.]+ - [0-9:.]+\](.*)$`)

// dropRepeatedTranscript removes the plain copy of the transcript that
// gleann-plugin-sound appends after the timestamped segments ("---" between
// them): every sentence would be indexed twice. The text is returned as it is
// unless the part after the last rule says exactly what the segments say.
func dropRepeatedTranscript(text string) string {
	i := strings.LastIndex(text, "\n---\n")
	if i < 0 {
		return text
	}
	stamped, plain := text[:i], strings.Join(strings.Fields(text[i+len("\n---\n"):]), "")
	segments := segmentLine.FindAllStringSubmatch(stamped, -1)
	if len(segments) == 0 {
		return text
	}
	for _, seg := range segments {
		said := strings.Join(strings.Fields(seg[1]), "")
		rest, ok := strings.CutPrefix(plain, said)
		if !ok {
			// "Speaker 1: text": the plain copy leaves the speaker out.
			if _, words, found := strings.Cut(said, ":"); found {
				rest, ok = strings.CutPrefix(plain, words)
			}
		}
		if !ok {
			return text
		}
		plain = rest
	}
	if plain != "" {
		return text
	}
	return strings.TrimSpace(stamped)
}
