package indexing

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// SkippedFile is a source file a sync left out because its content cannot be
// converted. What the index held for it before is kept; see skipMemory for when
// the file is tried again.
type SkippedFile struct {
	// Path is the absolute path of the file.
	Path string
	// Err says why it could not be converted.
	Err error
}

// pluginRejectsFile reports whether a plugin refused the file itself (too
// large, unsupported or unprocessable content). The answer is the same however
// often the file is sent, unlike a plugin that is down, busy or failing (5xx).
func pluginRejectsFile(err error) bool {
	var se *gleann.PluginStatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.StatusCode {
	case http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// readHere reports whether an upload is read by the built-in reader when the document
// plugin failed with err: a format whose whole text it reads, and a plugin that is away
// or has no program for it (.odt and .rtf need LibreOffice there). The caller of the
// upload would be told to wait for something that does not come. A scanned PDF is not
// among them: without the plugin only its title is left.
func readHere(ext string, err error) bool {
	switch ext {
	case ".odt", ".ods", ".odp", ".rtf":
		return !pluginRejectsFile(err)
	}
	return false
}

// ErrDamagedFile marks the error of a build of one explicit file (StrictReads)
// whose content the built-in reader could not make sense of.
var ErrDamagedFile = errors.New("the file is damaged, needs a password or is not what its name says")

// nativeRejectsFile reports whether the native reader failed on the content of
// a file, as opposed to failing to open or read it.
func nativeRejectsFile(err error) bool {
	var pe *fs.PathError
	return err != nil && !errors.As(err, &pe)
}

// readableWithoutPlugin reports whether a file that the document plugin did not
// convert still yields its text: through the native reader or as a text file.
// The bytes of an RTF file are text too, but markup that would only fill the
// index with noise.
func readableWithoutPlugin(native *gleann.NativeExtractor, path string) bool {
	if native.CanRead(path) {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return n > 0 && !looksBinary(head[:n]) && !bytes.HasPrefix(head[:n], []byte(`{\rtf`))
}

// shortReason is the part of err worth a warning line: a plugin's own message
// without the JSON around it.
func shortReason(err error) string {
	var se *gleann.PluginStatusError
	if errors.As(err, &se) && se.Message != "" {
		return se.Message
	}
	return err.Error()
}

// reportSkipped prints the files a sync left out.
func reportSkipped(p *printer, dir string, skipped []SkippedFile) {
	if len(skipped) == 0 {
		return
	}
	names := make([]string, 0, 5)
	for i, s := range skipped {
		if i == 5 {
			names = append(names, "...")
			break
		}
		names = append(names, sourceRel(dir, s.Path))
	}
	p.Printf("⚠️  %d file(s) skipped because their content cannot be converted: %s (earlier indexed content is kept; they are tried again when they change, when gleann or a plugin is updated, or after a day)\n",
		len(skipped), strings.Join(names, ", "))
}

// withoutSkipped returns files without the skipped ones.
func withoutSkipped(files []string, skipped []SkippedFile) []string {
	if len(skipped) == 0 {
		return files
	}
	skip := make(map[string]bool, len(skipped))
	for _, s := range skipped {
		skip[filepath.Clean(s.Path)] = true
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		if !skip[filepath.Clean(f)] {
			kept = append(kept, f)
		}
	}
	return kept
}
