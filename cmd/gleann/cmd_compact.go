package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

func printCompactUsage() {
	fmt.Println(`Usage: gleann index compact <name> [--check] [--json]
       gleann index compact --all [--check] [--json]

Compact an index's vector files in place by merging its delta vectors into a
dense main vector file and reclaiming dead vector slots from deleted or edited
sources — using ONLY the vectors already stored on disk (zero re-embedding, no
embedding model or server needed).

Concurrent search queries keep running without interruption while the new vector
graph is built in memory. If an index uses pruned embeddings or has missing
vector files, run 'gleann index repair <name>' instead.

Options:
  --check            Report dead slots and delta entries without modifying files.
                     Exits with status 1 when an index needs compaction.
  --all              Check or compact every index in the index directory.
  --json             Output structured JSON summary.
  --index-dir <dir>  Index storage directory (default: ~/.gleann/indexes)
  -h, --help         Show this help message`)
}

// cmdCompact implements `gleann index compact <name>|--all [--check] [--json]`.
func cmdCompact(args []string) {
	if wantsHelpIn(args, indexFlagSets["compact"]) {
		printCompactUsage()
		return
	}
	all := hasFlag(args, "--all")
	checkOnly := hasFlag(args, "--check")
	asJSON := hasFlag(args, "--json")
	if len(args) == 0 || (!all && strings.HasPrefix(args[0], "-")) {
		fmt.Fprintln(os.Stderr, "usage: gleann index compact <name> [--check] [--json]  |  gleann index compact --all [--check] [--json]")
		exitFunc(1)
		return
	}

	config := getConfig(args)
	applySavedConfig(&config, args)

	var names []string
	if all {
		metas, err := gleann.ListIndexes(config.IndexDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: cannot list indexes in %s: %v\n", config.IndexDir, err)
			exitFunc(1)
			return
		}
		for _, m := range metas {
			names = append(names, m.Name)
		}
		if len(names) == 0 {
			if asJSON {
				fmt.Println("[]")
			} else {
				fmt.Printf("No indexes found in %s.\n", config.IndexDir)
			}
			return
		}
	} else {
		names = []string{args[0]}
	}

	type jsonRow struct {
		Name      string                      `json:"name"`
		Before    *gleann.VectorFragmentation `json:"before,omitempty"`
		Compacted bool                        `json:"compacted"`
		Reused    int                         `json:"reused"`
		Embedded  int                         `json:"embedded"`
		Reclaimed int                         `json:"reclaimed_slots"`
		ElapsedMS int64                       `json:"elapsed_ms"`
		Error     string                      `json:"error,omitempty"`
	}

	var rows []jsonRow
	failed, needCompact, compacted, totalReclaimed := 0, 0, 0, 0
	var spent time.Duration

	for _, name := range names {
		res, err := indexing.Compact(context.Background(), indexing.CompactOptions{
			Config:    config,
			Name:      name,
			CheckOnly: checkOnly,
		})
		row := jsonRow{Name: name}
		if res != nil {
			row.Before = res.Before
			row.Compacted = res.Compacted
			row.Reused = res.Stats.Reused
			row.Embedded = res.Stats.Embedded
			row.Reclaimed = res.Stats.Removed
			row.ElapsedMS = res.ElapsedMS
		}
		if err != nil {
			failed++
			row.Error = err.Error()
			if !asJSON {
				fmt.Fprintf(os.Stderr, "❌ %s: %v\n", name, err)
			}
		} else if res.Before.LexicalOnly {
			if !asJSON {
				fmt.Printf("ℹ️  %s: lexical-only (%d passages, no vector files)\n", name, res.Before.LivePassages)
			}
		} else if checkOnly {
			if res.Before.NotExtractable != "" {
				failed++
				row.Error = res.Before.NotExtractable
				if !asJSON {
					fmt.Fprintf(os.Stderr, "⚠️  %s: %s — run 'gleann index repair %s'\n", name, res.Before.NotExtractable, name)
				}
			} else if res.Before.NeedsCompact {
				needCompact++
				if !asJSON {
					fmt.Printf("⚠️  %s: needs compaction (%d live passages, %d dead slots [%.1f%%], %d delta entries)\n",
						name, res.Before.LivePassages, res.Before.DeadSlots, res.Before.DeadShare*100, res.Before.DeltaEntries)
				}
			} else if !asJSON {
				fmt.Printf("✅ %s: already compact (%d passages, 0 dead slots, 0 delta entries)\n", name, res.Before.LivePassages)
			}
		} else if res.Compacted {
			compacted++
			totalReclaimed += res.Stats.Removed
			spent += res.Elapsed
			if !asJSON {
				fmt.Printf("✅ %s: compacted %d passages in %s (%d vectors reused, %d dead slots reclaimed, %d delta entries merged, %d embedded)\n",
					name, res.Stats.Passages, res.Elapsed.Round(time.Millisecond),
					res.Stats.Reused, res.Stats.Removed, res.Before.DeltaEntries, res.Stats.Embedded)
			}
		} else if !asJSON {
			fmt.Printf("✅ %s: already compact (%d passages, 0 dead slots, 0 delta entries)\n", name, res.Before.LivePassages)
		}
		rows = append(rows, row)
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rows)
	} else if compacted > 0 && len(names) > 1 {
		fmt.Printf("\nCompacted %d of %d index(es) in %s (%d dead slots reclaimed, 0 re-embedded).\n",
			compacted, len(names), spent.Round(time.Millisecond), totalReclaimed)
	}

	if checkOnly && needCompact > 0 {
		if !asJSON {
			fmt.Printf("\n%d index(es) have vector fragmentation — run: gleann index compact <name>  (or --all)\n", needCompact)
		}
		exitFunc(1)
		return
	}
	if failed > 0 {
		exitFunc(1)
	}
}
