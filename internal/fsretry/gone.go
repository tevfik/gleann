package fsretry

import (
	"errors"
	"io/fs"
	"syscall"
)

// IsGone reports whether err from looking at a path says that nothing is there:
// the path does not exist, or a directory in it was replaced by a file. Any other
// error (no permission, an I/O error) says nothing about the file.
func IsGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
