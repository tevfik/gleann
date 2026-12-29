package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

func cmdIngest(args []string) {
	if len(args) < 1 || wantsHelpIn(args, indexFlagSets["ingest"]) {
		printIngestUsage()
		if len(args) < 1 {
			exitFunc(1)
		}
		return
	}

	name := args[0]
	if strings.HasPrefix(name, "-") {
		fmt.Fprintln(os.Stderr, "error: index name is required before flags")
		printIngestUsage()
		exitFunc(2)
		return
	}

	jsonlPath := getFlag(args, "--jsonl")
	if jsonlPath == "" {
		fmt.Fprintln(os.Stderr, "error: --jsonl <file|-> is required")
		exitFunc(2)
		return
	}

	var reader io.Reader
	if jsonlPath == "-" {
		reader = os.Stdin
	} else {
		f, err := os.Open(jsonlPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: open %s: %v\n", jsonlPath, err)
			exitFunc(1)
			return
		}
		defer f.Close()
		reader = f
	}

	config := getConfig(args)
	applySavedConfig(&config, args)
	if !hasFlag(args, "--backend") && config.Backend == "" {
		config.Backend = gleann.DefaultConfig().Backend
	}

	var tags []string
	for _, t := range append(getAllFlags(args, "--tags"), getAllFlags(args, "--tag")...) {
		for _, part := range strings.Split(t, ",") {
			if part = strings.TrimSpace(part); part != "" {
				tags = append(tags, part)
			}
		}
	}

	descSet := hasFlag(args, "--desc")
	descVal := getFlag(args, "--desc")

	var mcpExposed *bool
	for i := 0; i < len(args); i++ {
		if args[i] == "--mcp" {
			exp := true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				exp = mcpFlagValue(args[i+1])
			}
			mcpExposed = &exp
		} else if strings.HasPrefix(args[i], "--mcp=") {
			exp := mcpFlagValue(strings.TrimPrefix(args[i], "--mcp="))
			mcpExposed = &exp
		}
	}

	quiet := hasFlag(args, "--quiet")
	jsonOut := hasFlag(args, "--json")

	stdOpts := stdOptions(config, indexing.ModeAll, true, false)
	stdOpts.ModelExplicit = modelExplicit(args)
	if quiet || jsonOut {
		stdOpts.Stdout = io.Discard
	}
	progressSurface := getFlag(args, "--progress")
	if quiet || jsonOut {
		if progressSurface == "" {
			progressSurface = string(gleann.SurfaceNone)
		}
	}
	stdOpts.Progress = embedProgress(progressSurface, name)

	res, err := indexing.IngestJSONL(context.Background(), indexing.JSONLIngestOptions{
		Options:        stdOpts,
		Name:           name,
		Reader:         reader,
		Tags:           tags,
		Description:    descVal,
		DescriptionSet: descSet,
		MCPExposed:     mcpExposed,
		InstantOnly:    hasFlag(args, "--instant") || hasFlag(args, "--lexical-only"),
		SkipInvalid:    hasFlag(args, "--skip-invalid"),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
		return
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return
	}

	action := "Updated"
	if res.Created {
		action = "Created"
	}
	fmt.Printf("✅ %s JSONL index %q (backend=%s): %d upserted, %d deleted, %d passages",
		action, res.Name, res.Backend, res.Upserted, res.Deleted, res.Passages)
	if res.Skipped > 0 {
		fmt.Printf(", %d skipped", res.Skipped)
	}
	fmt.Println()
}

func printIngestUsage() {
	fmt.Printf(`Usage: gleann index ingest <name> --jsonl <file|-> [options]

Create or incrementally update an index from newline-delimited JSON records.
Each line is a JSON object with:
  {"source":"git:commit/abc","text":"...","metadata":{...}}
  {"source":"git:commit/old","delete":true}

If "source" is omitted, "id" is used; if both are omitted, a content hash is
assigned. Re-ingesting the same "source" replaces its previous passages.
Records shorter than --chunk-size words stay as a single passage.

Options:
  --jsonl <file|->        JSONL input file, or '-' for stdin (required)
  --desc <description>    Human-readable description shown in MCP instructions
  --tags <t1,t2>          Comma-separated tags (alias: --tag)
  --mcp[=true|false]      Expose or hide the index from MCP (default: true)
  --instant               Lexical BM25 index only, no embeddings (alias: --lexical-only)
  --skip-invalid          Skip malformed or incomplete JSONL lines
  --json                  Output summary as JSON
  --progress <surface>    Progress reporting: plain (default), json, none

%s
`, configFlagsHelp)
}
