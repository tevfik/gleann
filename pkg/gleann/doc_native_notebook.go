package gleann

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/textenc"
)

// ── Jupyter notebooks ──────────────────────────────────────────
// A notebook is JSON with the text and code of its cells and what they printed.
// Read as plain text it is mostly quotes and the Base64 of its pictures.

// maxCellOutput is how many characters of one output of a cell are kept.
const maxCellOutput = 2000

// notebookText is a text that a notebook holds as one string or as lines.
type notebookText string

func (t *notebookText) UnmarshalJSON(data []byte) error {
	var lines []string
	if json.Unmarshal(data, &lines) == nil {
		*t = notebookText(strings.Join(lines, ""))
		return nil
	}
	var s string
	_ = json.Unmarshal(data, &s) // anything else is no text
	*t = notebookText(s)
	return nil
}

type notebookCell struct {
	Type    string       `json:"cell_type"`
	Source  notebookText `json:"source"`
	Input   notebookText `json:"input"` // code before format 4
	Outputs []struct {
		Text notebookText `json:"text"`
		Data struct {
			Plain notebookText `json:"text/plain"`
		} `json:"data"`
		Name  string `json:"ename"`
		Value string `json:"evalue"`
	} `json:"outputs"`
}

func (n *NativeExtractor) extractNotebook(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	var nb struct {
		Cells      []notebookCell `json:"cells"`
		Worksheets []struct {
			Cells []notebookCell `json:"cells"`
		} `json:"worksheets"` // before format 4
		Metadata struct {
			Kernel struct {
				Language string `json:"language"`
			} `json:"kernelspec"`
			Language struct {
				Name string `json:"name"`
			} `json:"language_info"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(textenc.Decode(data)), &nb); err != nil {
		return "", fmt.Errorf("open notebook: %w", err)
	}
	for _, sheet := range nb.Worksheets {
		nb.Cells = append(nb.Cells, sheet.Cells...)
	}
	language := nb.Metadata.Language.Name
	if language == "" {
		language = nb.Metadata.Kernel.Language
	}

	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	for _, c := range nb.Cells {
		text := strings.Trim(textenc.WithoutBase64(string(c.Source+c.Input)), "\r\n")
		if strings.TrimSpace(text) != "" {
			if c.Type == "code" {
				text = fenced(language, text)
			}
			b.WriteString(text + "\n\n")
		}
		for _, o := range c.Outputs {
			out := string(o.Text + o.Data.Plain)
			if o.Name != "" {
				out = o.Name + ": " + o.Value
			}
			if out = strings.TrimSpace(textenc.WithoutBase64(out)); out == "" {
				continue
			}
			if r := []rune(out); len(r) > maxCellOutput {
				out = string(r[:maxCellOutput]) + "\n…"
			}
			b.WriteString("Output:\n" + fenced("", out) + "\n\n")
		}
	}
	return b.String(), nil
}

// fenced returns text as a Markdown code block.
func fenced(language, text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + language + "\n" + strings.TrimRight(text, " \t\r\n") + "\n" + fence
}
