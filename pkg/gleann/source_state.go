package gleann

import (
	"os"
	"path/filepath"

	"github.com/tevfik/gleann/internal/store"
)

// SourceState is the size and modification time a source file had when it was
// read for the index. Embedding takes long, and the file can change meanwhile:
// the manifest must describe the text that was read, not the file as it is at
// the end, or no later sync would notice the edit.
type SourceState struct {
	Size    int64
	ModTime int64 // nanoseconds since the epoch
}

// SourceStateOf is the state in info.
func SourceStateOf(info os.FileInfo) SourceState {
	return SourceState{Size: info.Size(), ModTime: info.ModTime().UnixNano()}
}

// SetSourceStates gives the builder the states of the files behind the items it
// is about to write, keyed by source (the items' "source" metadata), as they
// were right before each file was read. The builder looks a source up when it
// writes it, so the caller may add to the map between two calls. A source that
// is not in the map gets the state the file has when it is written.
func (b *LeannBuilder) SetSourceStates(states map[string]SourceState) { b.sourceStates = states }

// readFileRow is fileRowFor for a source that was read earlier, in the state
// states records. A file that changed since then gets a row without a hash,
// which no file matches: the next sync reads it again.
func readFileRow(source, sourceDir string, states map[string]SourceState) store.FileRow {
	row := fileRowFor(source, sourceDir)
	read, ok := states[source]
	if !ok {
		return row
	}
	// Checked after the hash was taken, so an edit during it is seen as well.
	abs := source
	if sourceDir != "" && !filepath.IsAbs(source) {
		abs = filepath.Join(sourceDir, source)
	}
	fi, err := os.Stat(abs)
	if err != nil || SourceStateOf(fi) != read {
		row.Hash = ""
	}
	row.Size, row.MtimeNS = read.Size, read.ModTime
	return row
}
