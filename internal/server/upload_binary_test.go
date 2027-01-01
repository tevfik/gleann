package server

import (
	"net/http"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// An Excel file that is only called .csv was indexed as rubbish.
func TestUploadRefusesAnExcelFileCalledCSV(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	if w := doUpload(t, h, "up", "list.csv", "PK\x03\x04\x14\x00\x00\x00\x08\x00xl/worksheets/sheet1.xml"); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("upload: %d %s", w.Code, w.Body)
	}
	if _, err := gleann.GetIndexMeta(cfg.IndexDir, "up"); err == nil {
		t.Error("an index stayed")
	}
}
