package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("writeJSON encode error: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// writeInternalError answers status with a short message and a random error
// id, and logs the full error under that id: the error text (builder, SQLite
// and file system errors, build logs) carries local paths and must not reach a
// client.
func writeInternalError(w http.ResponseWriter, status int, what string, err error) {
	id := newErrorID()
	log.Printf("%s (error %s): %v", what, id, err)
	writeError(w, status, fmt.Sprintf("%s (error id %s): see the server log", what, id))
}

// newErrorID returns a short random id that ties a 500 response to its server
// log line (the server has no request id of its own outside pass-through).
func newErrorID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()&0xffffffff, 16)
	}
	return hex.EncodeToString(b[:])
}

// absPathRE matches absolute paths (unix, and Windows with a drive letter) in a
// message; a plugin that echoes the temporary path of the upload would leak it.
var absPathRE = regexp.MustCompile(`(^|[\s"'(=])(?:[A-Za-z]:\\|/)(?:[^\s"'<>:;,()\[\]{}]+[/\\])+([^\s"'<>:;,()\[\]{}/\\]*)`)

// stripAbsPaths reduces every absolute path in s to its file name.
func stripAbsPaths(s string) string {
	return absPathRE.ReplaceAllString(s, "$1$2")
}
