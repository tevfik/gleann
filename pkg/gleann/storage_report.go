package gleann

import "github.com/tevfik/gleann/pkg/configpath"

// StorageReport is the shared payload of GET /api/storage and the
// gleann_storage MCP tool: the index directory's usage plus the whole gleann
// data folder (configuration, models, memory, indexes) with its top-level
// entries.
type StorageReport struct {
	IndexUsage
	DataDir     string           `json:"data_dir"`
	DataBytes   int64            `json:"data_bytes"`
	DataFolders map[string]int64 `json:"data_folders"`
}

// BuildStorageReport builds the storage report from an already measured data
// directory usage (when dataUsage is nil it is measured here). dataDir may be
// empty when the configuration directory cannot be resolved; the report then
// carries only the index-directory part.
func BuildStorageReport(indexDir, dataDir string, dataUsage *DirUsage) (StorageReport, error) {
	usage, err := MeasureIndexUsage(indexDir)
	if err != nil {
		return StorageReport{}, err
	}
	rep := StorageReport{IndexUsage: usage, DataFolders: map[string]int64{}}
	if dataDir == "" {
		return rep, nil
	}
	var du DirUsage
	if dataUsage != nil {
		du = *dataUsage
	} else {
		du, err = MeasureDir(dataDir)
		if err != nil {
			return rep, err
		}
	}
	rep.DataDir, rep.DataBytes, rep.DataFolders = du.Dir, du.Bytes, du.Folders
	return rep, nil
}

// MeasureStorageReport measures the index directory and the configured gleann
// data folder without a cache.
func MeasureStorageReport(indexDir string) (StorageReport, error) {
	home, err := configpath.GetConfigDir()
	if err != nil {
		home = ""
	}
	return BuildStorageReport(indexDir, home, nil)
}
