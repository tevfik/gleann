package indexadmin

import (
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/tevfik/gleann/pkg/gleann"
)

// VisibleStorage is the storage report for a client that may use only some
// indexes: it counts those for which visible is true. The size of the data
// folder and the free disk space, which all clients share, are left out.
func VisibleStorage(indexDir string, visible func(*gleann.IndexMeta) bool) (gleann.StorageReport, error) {
	rep := gleann.StorageReport{IndexUsage: gleann.IndexUsage{IndexDir: indexDir}, DataFolders: map[string]int64{}}
	metas, err := gleann.ListIndexes(indexDir)
	if err != nil {
		return rep, err
	}
	for i := range metas {
		if !visible(&metas[i]) {
			continue
		}
		du, err := gleann.MeasureDir(filepath.Join(indexDir, metas[i].Name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return rep, err
		}
		rep.Indexes++
		rep.Passages += metas[i].NumPassages
		rep.Bytes += du.Bytes
	}
	return rep, nil
}
