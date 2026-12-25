package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/pkg/gleann"
)

// docFlagSets are the flags of the `gleann doc` subcommands.
var docFlagSets = map[string]flagSet{
	"list": configFlags.union(flagSet{
		"--index": true, "--type": true, "--prefix": true, "--limit": true, "--offset": true, "--json": false,
	}),
	"info": configFlags.union(flagSet{"--index": true, "--json": false}),
	"read": configFlags.union(flagSet{
		"--index": true, "--mode": true, "--lines": true, "--query": true,
		"--section": true, "--max-lines": true, "--max-tokens": true,
	}),
}

func printDocUsage() {
	fmt.Println(`Usage: gleann doc <list|info|read> [options]

Read and describe the documents an index holds: PDFs (also image-only scans),
DOCX/PPTX/XLSX files, images and audio/video recordings are stored as
extracted text (text layer, OCR, speech-to-text), which grep and cat cannot see.
These commands work on the index's record store only; no embedding server is needed.

Commands:
  list [index]         List the converted documents of an index
  info <path>          Say what a document is: type, how its text was obtained,
                       plugin, pages, size, passages, index time, stale or not
  read <path>          Print the extracted text of a document (never raw bytes)

Options:
  --index <name>       Index to use (list: required when several exist; info/read:
                       default is the index whose source directory holds <path>)
  --type <t>           list: converted (default), all, pdf, office, audio, video,
                       image, or one extension such as docx
  --prefix <p>         list: only paths below this prefix, e.g. reports/2024/
  --limit <n>          list: page size (default 50, max 200)
  --offset <n>         list: skip the first n documents
  --json               list, info: JSON output
  --mode <m>           read: full (default), auto, lines, task, map, entropy, aggressive
  --lines <a:b[,c:d]>  read: line ranges of the text, such as 10:50 or 12
  --query <text>       read: print only the parts about this
  --section <id|title> read: extract one TOC section by ID (e.g. s0.1) or heading title
  --max-lines <n>      read: at most n lines
  --max-tokens <n>     read: cut the output at about n tokens (default: no cut)
  -h, --help           Show this help

Examples:
  gleann doc list --type audio
  gleann doc list --prefix reports/ --limit 20 --offset 20
  gleann doc info reports/scan_1.pdf
  gleann doc read reports/scan_1.pdf --mode map
  gleann doc read talks/call.flac --mode task --query "budget"

A document that is not indexed yet: gleann index sync <name> --files <path>`)
}

func cmdDoc(args []string) {
	if len(args) == 0 {
		printDocUsage()
		return
	}
	sub, subArgs := args[0], args[1:]
	switch sub {
	case "help", "--help", "-h":
		printDocUsage()
		return
	}
	fs, ok := docFlagSets[sub]
	if !ok {
		fmt.Fprintf(os.Stderr, "gleann doc: unknown subcommand %q (want list, info or read)\n", sub)
		exitFunc(2)
		return
	}
	if wantsHelpIn(subArgs, fs) {
		printDocUsage()
		return
	}
	rejectUnknownFlags("doc "+sub, subArgs, fs)

	config := getConfig(subArgs)
	applySavedConfig(&config, subArgs)
	subArgs = expandFlagValues(subArgs, fs)
	indexName := getFlag(subArgs, "--index")

	switch sub {
	case "list":
		cmdDocList(config, indexName, subArgs)
	case "info":
		cmdDocInfo(config, indexName, subArgs)
	case "read":
		cmdDocRead(config, indexName, subArgs)
	}
}

func docFail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
	exitFunc(1)
}

func docIntFlag(args []string, flag string) int {
	v := getFlag(args, flag)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		fmt.Fprintf(os.Stderr, "error: %s must be a whole number >= 0, got %q\n", flag, v)
		exitFunc(2)
	}
	return n
}

func docHumanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func cmdDocList(config gleann.Config, indexName string, args []string) {
	if name := freeText(args, docFlagSets["list"]); name != "" { // as in "gleann search <index> <query>"
		if indexName != "" && indexName != name {
			docFail("two indexes are named: %q and %q", indexName, name)
			return
		}
		indexName = name
	}
	if indexName == "" {
		indexes, err := gleann.ListIndexes(config.IndexDir)
		if err != nil || len(indexes) == 0 {
			docFail("no index found. Build an index first with: gleann index build <name> --docs <dir>")
			return
		}
		if indexName = defaultIndex(indexes); indexName == "" {
			var names []string
			for _, m := range indexes {
				names = append(names, m.Name)
			}
			docFail("several indexes exist (%s): pass --index <name>", strings.Join(names, ", "))
			return
		}
	}
	typ, prefix := getFlag(args, "--type"), getFlag(args, "--prefix")
	limit, offset := docIntFlag(args, "--limit"), docIntFlag(args, "--offset")
	docs, total, err := gleann.ListStoredDocuments(context.Background(), config.IndexDir, indexName,
		gleann.DocumentFilter{Prefix: prefix, Type: typ}, limit, offset)
	if err != nil {
		docFail("%v", err)
		return
	}
	if limit == 0 {
		limit = 50
	}
	if hasFlag(args, "--json") {
		if docs == nil {
			docs = []gleann.DocumentInfo{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"index": indexName, "total": total, "offset": offset, "limit": limit, "documents": docs})
		return
	}
	filter := typ
	if filter == "" {
		filter = "converted"
	}
	fmt.Printf("Documents in index %q (type=%s): %d total", indexName, filter, total)
	if len(docs) > 0 {
		fmt.Printf(", showing %d-%d", offset+1, offset+len(docs))
	}
	fmt.Println()
	for _, d := range docs {
		line := fmt.Sprintf("- %s [%s] %s", d.Source, d.Type, d.Method)
		if d.HasText {
			line += fmt.Sprintf("; %d passages", d.Passages)
		}
		if d.Pages > 0 {
			line += fmt.Sprintf("; %d pages", d.Pages)
		}
		if d.SizeBytes > 0 {
			line += "; " + docHumanBytes(d.SizeBytes)
		}
		if d.IndexedAt != "" {
			line += "; indexed " + d.IndexedAt
		}
		fmt.Println(line)
	}
	if offset+len(docs) < total {
		fmt.Printf("More: --offset %d\n", offset+len(docs))
	}
}

// docTarget resolves the path argument of info and read to an index and source.
func docTarget(config gleann.Config, indexName string, args []string, fs flagSet) (index, source, path string) {
	path = freeText(args, fs)
	if path == "" {
		docFail("a document path is required (see: gleann doc --help)")
		return
	}
	index, source, err := gleann.LocateDocument(config.IndexDir, indexName, path)
	if err != nil {
		docFail("%v", err)
	}
	return index, source, path
}

func cmdDocInfo(config gleann.Config, indexName string, args []string) {
	index, source, _ := docTarget(config, indexName, args, docFlagSets["info"])
	info, found, err := gleann.StoredDocumentInfo(context.Background(), config.IndexDir, index, source)
	if err != nil {
		docFail("%v", err)
		return
	}
	var full string
	if meta, mErr := gleann.GetIndexMeta(config.IndexDir, index); mErr == nil {
		full = filepath.Join(meta.SourceDir, filepath.FromSlash(source))
	}
	st, statErr := os.Stat(full)
	onDisk := full != "" && statErr == nil && !st.IsDir()
	stale := found && onDisk && (info.SizeBytes != 0 && st.Size() != info.SizeBytes || info.MtimeNS != 0 && st.ModTime().UnixNano() != info.MtimeNS)

	if hasFlag(args, "--json") {
		out := map[string]any{"index": index, "indexed": found, "on_disk": onDisk}
		if found {
			out["document"] = info
		} else {
			out["source"] = source
		}
		if stale {
			out["stale"] = true
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		if !found {
			exitFunc(1)
		}
		return
	}
	fmt.Printf("source: %s\nindex: %s\n", source, index)
	if !found {
		fmt.Printf("indexed: no\n")
		if gleann.IsConvertibleDocument(source) && onDisk {
			fmt.Printf("Index it with: gleann index sync %s --files %q\n", index, source)
		}
		exitFunc(1)
		return
	}
	if info.Category != "" {
		fmt.Printf("type: %s (%s)\n", info.Type, info.Category)
	} else {
		fmt.Printf("type: %s\n", info.Type)
	}
	if info.HasText {
		fmt.Printf("indexed: yes, %d passages, %s of text\n", info.Passages, docHumanBytes(int64(info.Chars)))
	} else {
		fmt.Println("indexed: yes, but no text was extracted from it")
	}
	fmt.Printf("text obtained by: %s\n", info.Method)
	if info.Extractor != "" {
		fmt.Printf("extractor: %s\n", info.Extractor)
	} else if info.HasText {
		fmt.Println("extractor: unknown (indexed before this was recorded)")
	}
	if info.Plugin != "" {
		fmt.Printf("plugin: %s %s\n", info.Plugin, info.PluginVersion)
	}
	if info.Title != "" {
		fmt.Printf("title: %s\n", info.Title)
	}
	if info.Pages > 0 {
		fmt.Printf("pages: %d\n", info.Pages)
	}
	if info.Category == gleann.DocCategoryAudio || info.Category == gleann.DocCategoryVideo {
		fmt.Println("duration, language: not recorded by the index")
	}
	if info.SizeBytes > 0 {
		fmt.Printf("size: %s (%d bytes)\n", docHumanBytes(info.SizeBytes), info.SizeBytes)
	}
	if info.IndexedAt != "" {
		fmt.Printf("indexed at: %s\n", info.IndexedAt)
	}
	switch {
	case !onDisk:
		fmt.Println("file: no longer on disk (the indexed text can still be read)")
	case stale:
		fmt.Printf("status: stale, the file changed since it was indexed. Refresh: gleann index sync %s --files %q\n", index, source)
	default:
		fmt.Println("status: up to date")
	}
}

func cmdDocRead(config gleann.Config, indexName string, args []string) {
	index, source, _ := docTarget(config, indexName, args, docFlagSets["read"])
	ctx := context.Background()
	mode := gleann.ReadMode(getFlag(args, "--mode"))
	lines, query := getFlag(args, "--lines"), getFlag(args, "--query")
	mode = gleann.ModeFor(mode, lines, query)
	section := getFlag(args, "--section")
	maxLines, maxTokens := docIntFlag(args, "--max-lines"), docIntFlag(args, "--max-tokens")

	meta, mErr := gleann.GetIndexMeta(config.IndexDir, index)
	if mErr != nil {
		docFail("%v", mErr)
		return
	}
	full := filepath.Join(meta.SourceDir, filepath.FromSlash(source))
	// The file decides, as for the MCP tools: a text file is read from disk,
	// a binary file (PDF, scan, office file, recording) as the text the index
	// extracted from it, never as bytes.
	bin := gleann.IsConvertibleDocument(full)
	if !bin {
		if _, statErr := os.Stat(full); statErr == nil {
			b, bErr := gleann.IsBinaryFile(full)
			if bErr != nil {
				docFail("%v", bErr)
				return
			}
			bin = b
		}
	}
	var out, note string
	if section != "" {
		// The document graph is the primary section source; if it holds no
		// matching section, fall back to the stored/disk text below.
		if sec, found, err := gleann.ReadIndexedSection(ctx, config.IndexDir, index, source, section); err == nil && found {
			secText := trimToMaxLines(sec.Text, maxLines)
			out, note = gleann.LimitTokens(secText, maxTokens)
			fmt.Println(strings.TrimRight(out, "\n"))
			if note != "" {
				fmt.Fprintln(os.Stderr, note)
			}
			return
		}
	}
	if bin {
		text, _, found, err := gleann.StoredDocumentText(ctx, config.IndexDir, index, source)
		if err != nil {
			docFail("%v", err)
			return
		}
		if !found {
			docFail("%s is a binary file and the index %q holds no extracted text for it, so it cannot be read as text.\nIndex it with: gleann index sync %s --files %q", source, index, index, source)
			return
		}
		if section != "" {
			sec, sErr := gleann.ExtractMarkdownSection(text, section)
			if sErr != nil {
				docFail("%v", sErr)
				return
			}
			secText := trimToMaxLines(sec.Text, maxLines)
			out, note = gleann.LimitTokens(secText, maxTokens)
		} else {
			out, _, note, err = gleann.ReadDocumentText(source, text, mode, lines, query, maxLines, maxTokens)
			if err != nil {
				docFail("%v", err)
				return
			}
		}
	} else {
		// A text file: the same read modes as the gleann_read tool.
		if section != "" {
			raw, rErr := os.ReadFile(full)
			if rErr != nil {
				// Disk gone: use the stored extracted text when the index has it.
				if text, _, found, stErr := gleann.StoredDocumentText(ctx, config.IndexDir, index, source); stErr == nil && found {
					raw, rErr = []byte(text), nil
				}
			}
			if rErr != nil {
				docFail("%v", rErr)
				return
			}
			sec, sErr := gleann.ExtractMarkdownSection(textenc.Decode(raw), section)
			if sErr != nil {
				docFail("%v", sErr)
				return
			}
			secText := trimToMaxLines(sec.Text, maxLines)
			out, note = gleann.LimitTokens(secText, maxTokens)
		} else {
			if mode == "" {
				mode = gleann.ReadModeFull
			}
			text, err := gleann.ReadFileWithMode(full, gleann.ReadModeOptions{Mode: mode, LineRanges: lines, TaskQuery: query, MaxLines: maxLines})
			if err != nil {
				// Disk gone: fall back to stored extracted text when the index has it.
				if stored, _, found, stErr := gleann.StoredDocumentText(ctx, config.IndexDir, index, source); stErr == nil && found {
					out, _, note, err = gleann.ReadDocumentText(source, stored, mode, lines, query, maxLines, maxTokens)
					if err != nil {
						docFail("%v", err)
						return
					}
					fmt.Println(strings.TrimRight(out, "\n"))
					if note != "" {
						fmt.Fprintln(os.Stderr, note)
					}
					return
				}
				docFail("%v", err)
				return
			}
			out, note = gleann.LimitTokens(text, maxTokens)
		}
	}
	fmt.Println(strings.TrimRight(out, "\n"))
	if note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
}

func trimToMaxLines(text string, maxLines int) string {
	if maxLines <= 0 {
		return text
	}
	ls := strings.Split(text, "\n")
	if len(ls) <= maxLines {
		return text
	}
	return strings.Join(ls[:maxLines], "\n") + fmt.Sprintf("\n... (%d more lines truncated)", len(ls)-maxLines)
}
