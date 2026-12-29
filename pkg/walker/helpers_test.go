package walker

import "io/fs"

// CollectFiles walks root and returns all non-ignored file paths that satisfy the optional filter.
func CollectFiles(root string, opts Options, filter func(path string, d fs.DirEntry) bool) ([]string, error) {
	var files []string
	err := Walk(root, opts, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filter != nil && !filter(path, d) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	return files, err
}
