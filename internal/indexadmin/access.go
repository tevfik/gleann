package indexadmin

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"syscall"

	"github.com/tevfik/gleann/pkg/gleann"
)

// ErrAccessDenied marks a request for an index that the client may not use.
var ErrAccessDenied = errors.New("access denied")

// AllowedTags returns the tags GLEANN_TAGS restricts the server to (nil when
// no restriction is configured).
func AllowedTags() []string {
	var allowed []string
	for _, t := range strings.Split(os.Getenv("GLEANN_TAGS"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			allowed = append(allowed, t)
		}
	}
	return allowed
}

// ErrIndexForbidden is the one refusal a tag-restricted client gets for an
// index it may not use, whatever the reason: other tags, no such index, or
// metadata that cannot be read. The reasons must not be distinguishable.
func ErrIndexForbidden(name string) error {
	return fmt.Errorf("%w: index %q does not match required tags (%s)", ErrAccessDenied, name, os.Getenv("GLEANN_TAGS"))
}

// IndexMissing reports whether err from reading an index's metadata means the
// index does not exist: no metadata file, or a plain file where the index
// directory should be.
func IndexMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// MemoryVectorsIndex is the index that mirrors the memory entities of name.
func MemoryVectorsIndex(name string) string { return name + "_memory_vectors" }

// CheckMemoryVectorsAccess guards the index that mirrors the memory entities
// of name (MemoryVectorsIndex). The memory syncer creates it without tags, so
// an untagged one is its own; one that carries tags was built by a client, and
// under GLEANN_TAGS a write must not reach it unless the tags match.
func CheckMemoryVectorsAccess(indexDir, name string) error {
	allowed := AllowedTags()
	if len(allowed) == 0 {
		return nil
	}
	mirror := MemoryVectorsIndex(name)
	meta, err := gleann.GetIndexMeta(indexDir, mirror)
	switch {
	case IndexMissing(err):
		return nil
	case err != nil:
		log.Printf("access check for index %q: %v", mirror, err)
		return ErrIndexForbidden(mirror)
	case len(meta.Tags) > 0 && !meta.HasAnyTag(allowed):
		return ErrIndexForbidden(mirror)
	}
	return nil
}
