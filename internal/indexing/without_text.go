package indexing

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// isPaperDocument reports whether a file is a document one expects to find by
// its text: a PDF, an office file or an e-book, not a picture or a recording.
func isPaperDocument(path string) bool {
	switch gleann.DocumentCategory(path) {
	case gleann.DocCategoryPDF, gleann.DocCategoryOffice:
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".pages", ".numbers", ".xlsb", ".vsdx", ".one", ".pst", ".djvu", ".mobi", ".azw3": // nothing reads them
		return true
	}
	return false
}

// unreadableDocument reports whether a file that a build leaves out is a
// document that is only missing a reader. In code mode documents are left out
// on purpose.
func unreadableDocument(path string, co CollectOptions) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return co.Mode != ModeCode && isPaperDocument(path) &&
		(co.NativeExtractor == nil || !co.NativeExtractor.CanRead(path)) &&
		(co.PluginManager == nil || co.PluginManager.FindDocumentExtractor(ext) == nil)
}

// onlyTitle reports whether the built-in reader found nothing in a document but
// the heading it makes from the name of the file.
func onlyTitle(text, path string) bool {
	return isPaperDocument(path) && strings.TrimSpace(text) == "# "+filepath.Base(path)
}

// reportWithoutText names the documents of a build that cannot be found by
// their text. converts says whether a document plugin is there.
func reportWithoutText(p *printer, dir string, paths []string, converts bool) {
	if len(paths) == 0 {
		return
	}
	names := make([]string, len(paths))
	for i, path := range paths {
		names[i] = sourceRel(dir, path)
	}
	slices.Sort(names)
	if len(names) > 5 {
		names = append(names[:5], "...")
	}
	hint := "they hold no text, or no reader knows their type"
	if !converts {
		hint = "scans and old Office files (.doc, .xls, .ppt) need the document plugin: gleann plugin install gleann-plugin-docs"
	}
	p.Printf("⚠️  %d document(s) without text in the index: %s (%s)\n", len(paths), strings.Join(names, ", "), hint)
}
