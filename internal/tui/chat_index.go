package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// handleIndexCommand handles /index subcommands.
func (m *ChatModel) handleIndexCommand(args string) string {
	// Handle "add" and "remove" subcommands for multi-index.
	if strings.HasPrefix(args, "add ") {
		return m.handleIndexAdd(strings.TrimPrefix(args, "add "))
	}
	if strings.HasPrefix(args, "remove ") {
		return m.handleIndexRemove(strings.TrimPrefix(args, "remove "))
	}

	if args == "" || args == "info" {
		info := fmt.Sprintf("📊 **Index:** %s\n🤖 **Model:** %s\n🔤 **Embedding:** %s/%s",
			m.indexName, m.modelName, m.embeddingProvider, m.embeddingModel)

		if args == "info" {
			// Try to get more details from the index metadata.
			idxDir := ""
			if cfg := LoadSavedConfig(); cfg != nil {
				idxDir = cfg.IndexDir
			}
			if idxDir != "" {
				indexes, err := gleann.ListIndexes(idxDir)
				if err == nil {
					for _, idx := range indexes {
						if idx.Name == m.indexName {
							info += fmt.Sprintf("\n📦 **Vectors:** %d\n📐 **Dimensions:** %d\n🏗 **Backend:** %s\n📅 **Created:** %s",
								idx.NumPassages, idx.Dimensions, idx.Backend, idx.CreatedAt.Format("2006-01-02"))
							break
						}
					}
				}
			}
		} else {
			// List available indexes.
			if cfg := LoadSavedConfig(); cfg != nil && cfg.IndexDir != "" {
				indexes, err := gleann.ListIndexes(cfg.IndexDir)
				if err == nil && len(indexes) > 0 {
					info += "\n\n**Available indexes:**"
					for _, idx := range indexes {
						marker := "  "
						if idx.Name == m.indexName {
							marker = "▸ "
						}
						info += fmt.Sprintf("\n%s%s (%d vectors)", marker, idx.Name, idx.NumPassages)
					}
				}
			}
			info += "\n\n**Switch:** `/index <name>` • **Details:** `/index info`"
			info += "\n**Multi-index:** `/index add <name>` • `/index remove <name>`"
			if len(m.activeIndexes) > 0 {
				info += fmt.Sprintf("\n**Active indexes:** %s + %s", m.indexName, strings.Join(m.activeIndexes, ", "))
			}
		}
		return info
	}

	// Switch to a different index.
	newIndex := args
	cfg := LoadSavedConfig()
	if cfg == nil || cfg.IndexDir == "" {
		return "⚠ No index directory configured."
	}
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil {
		return fmt.Sprintf("⚠ Error listing indexes: %s", err)
	}
	found := false
	for _, idx := range indexes {
		if idx.Name == newIndex {
			found = true
			break
		}
	}
	if !found {
		return fmt.Sprintf("⚠ Index %q not found. Use `/index` to list available indexes.", newIndex)
	}

	if err := m.applyScope([]string{newIndex}); err != nil {
		return fmt.Sprintf("⚠ Failed to switch to index %q: %s", newIndex, err)
	}
	return fmt.Sprintf("✅ Switched to index %q", newIndex)
}

// applyScope switches the active searcher when SearcherLoader is wired.
// If SearcherLoader is nil (e.g. unit tests without a live store), it updates
// only the name/activeIndexes fields so existing command tests stay valid.
func (m *ChatModel) applyScope(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("at least one index is required")
	}
	if SearcherLoader != nil && m.chat != nil {
		s, err := SearcherLoader(context.Background(), names)
		if err != nil {
			return err
		}
		old := m.chat.GetSearcher()
		m.chat.SetSearcher(s)
		m.indexName = names[0]
		m.activeIndexes = append([]string(nil), names[1:]...)
		m.applyReranker()
		if old != nil {
			_ = old.Close()
		}
		return nil
	}
	m.indexName = names[0]
	m.activeIndexes = append([]string(nil), names[1:]...)
	return nil
}

// handleIndexAdd adds an additional index for concurrent multi-index search.
func (m *ChatModel) handleIndexAdd(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Usage: /index add <name>"
	}
	if name == m.indexName {
		return fmt.Sprintf("⚠ %q is already the primary index.", name)
	}
	for _, n := range m.activeIndexes {
		if n == name {
			return fmt.Sprintf("⚠ %q is already active.", name)
		}
	}
	cfg := LoadSavedConfig()
	if cfg == nil || cfg.IndexDir == "" {
		return "⚠ No index directory configured."
	}
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil {
		return fmt.Sprintf("⚠ Error listing indexes: %s", err)
	}
	found := false
	for _, idx := range indexes {
		if idx.Name == name {
			found = true
			break
		}
	}
	if !found {
		return fmt.Sprintf("⚠ Index %q not found.", name)
	}
	next := append([]string{m.indexName}, m.activeIndexes...)
	next = append(next, name)
	if err := m.applyScope(next); err != nil {
		return fmt.Sprintf("⚠ Failed to add index %q: %s", name, err)
	}
	return fmt.Sprintf("➕ Added index %q. Queries now search: %s, %s",
		name, m.indexName, strings.Join(m.activeIndexes, ", "))
}

// handleIndexRemove removes an index from the multi-index set.
func (m *ChatModel) handleIndexRemove(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Usage: /index remove <name>"
	}
	for i, n := range m.activeIndexes {
		if n == name {
			nextActive := append([]string(nil), m.activeIndexes[:i]...)
			nextActive = append(nextActive, m.activeIndexes[i+1:]...)
			next := append([]string{m.indexName}, nextActive...)
			if err := m.applyScope(next); err != nil {
				return fmt.Sprintf("⚠ Failed to remove index %q: %s", name, err)
			}
			msg := fmt.Sprintf("➖ Removed index %q.", name)
			if len(m.activeIndexes) > 0 {
				msg += fmt.Sprintf(" Active: %s, %s", m.indexName, strings.Join(m.activeIndexes, ", "))
			} else {
				msg += fmt.Sprintf(" Querying only: %s", m.indexName)
			}
			return msg
		}
	}
	return fmt.Sprintf("⚠ Index %q is not in the active set.", name)
}
