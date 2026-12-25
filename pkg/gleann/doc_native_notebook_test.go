package gleann

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNotebook: a notebook is read as its text, code and printed output, not
// as JSON with the Base64 of its pictures.
func TestNotebook(t *testing.T) {
	picture := strings.Repeat("iVBORw0K", 1000)
	for name, tc := range map[string]struct{ in, want string }{
		"format 4": {`{"cells":[
{"cell_type":"markdown","source":["# Study\n","Some text. ![p](data:image/png;base64,` + picture + `)"],"attachments":{"a.png":{"image/png":"` + picture + `"}}},
{"cell_type":"code","source":"x = 1\nprint(x)\n","outputs":[
 {"output_type":"stream","text":["1\n"]},
 {"output_type":"display_data","data":{"image/png":"` + picture + `","text/plain":["<Figure>"]}},
 {"output_type":"execute_result","data":{"text/plain":"` + strings.Repeat("9", 3000) + `"}},
 {"output_type":"error","ename":"KeyError","evalue":"'name'","traceback":["\u001b[0;31mnoise"]}]},
{"cell_type":"code","source":[],"outputs":[]}],
"metadata":{"language_info":{"name":"python"}},"nbformat":4}`,
			"# Study\nSome text. ![p](data:image/png;base64,…)\n\n```python\nx = 1\nprint(x)\n```\n\nOutput:\n```\n1\n```\n\nOutput:\n```\n<Figure>\n```\n\nOutput:\n```\n" +
				strings.Repeat("9", maxCellOutput) + "\n…\n```\n\nOutput:\n```\nKeyError: 'name'\n```\n\n"},
		"format 3": {`{"worksheets":[{"cells":[{"cell_type":"code","input":["y = 2"]}]}],"metadata":{},"nbformat":3}`, "```\ny = 2\n```\n\n"},
		"empty":    {`{"cells":[]}`, ""},
	} {
		path := filepath.Join(t.TempDir(), "n.ipynb")
		if err := os.WriteFile(path, []byte(tc.in), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := NewNativeExtractor().Extract(path)
		if want := "# n.ipynb\n\n" + tc.want; err != nil || got != want {
			t.Errorf("%s: %v\ngot:\n%s\nwant:\n%s", name, err, got, want)
		}
	}
	path := filepath.Join(t.TempDir(), "bad.ipynb")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewNativeExtractor().Extract(path); err == nil {
		t.Error("a damaged notebook gave no error")
	}
}
