package gleann

import (
	"maps"
	"regexp"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/modules/chunking"
)

// Every passage has the date of its document in its metadata, so that a search can be
// limited to a time and ordered by it (SearchConfig.DateFrom, DateTo, Order) without
// reading a date out of the words of a question or of a text.
const (
	// MetaDate is the key of the date: "2026-12-15" or "2026-12-15T10:00", on the
	// clock of the machine that indexed.
	MetaDate = chunking.DateKey
	// MetaDateSource is the key of where the date is from.
	MetaDateSource = "date_source"
)

// Where the date of a passage is from, the most telling first.
const (
	DateFromDocument = "document"   // stated for it: when a message was sent, an event starts, an invoice was issued
	DateFromName     = "name"       // in the name of the file: "2023-05 electricity.pdf"
	DateFromProps    = "properties" // in the properties of the file: when a PDF was created, an Office file last saved
	DateFromFile     = "file"       // when the file was last written
	DateFromAdding   = "added"      // when the passage was added, for one that is not from a file

	// noFileTime marks an item of a file that was only just written here
	// (WithoutFileTimes). It is not stored.
	noFileTime = "no file time"
)

const dateWithClock = "2006-01-02T15:04"

// isDate tells a date of this form from other text under the same key.
var isDate = regexp.MustCompile(`^\d{4}-\d\d-\d\d(?:T\d\d:\d\d)?$`)

// passageDate is the date of a passage as it is stored, or "" for one without.
func passageDate(md map[string]any) string {
	if d, _ := md[MetaDate].(string); isDate.MatchString(d) {
		return d
	}
	return ""
}

// WithoutFileTimes tells that the files of items were only just written here, as the
// file of an upload is. When a file was written then says nothing about its document: a
// contract that is uploaded today is not of today. Its passages have the date that the
// document states, or that of its name or its properties, or none.
func WithoutFileTimes(items []Item) {
	for i := range items {
		if items[i].Metadata[MetaDate] != nil {
			continue
		}
		md := make(map[string]any, len(items[i].Metadata)+1)
		maps.Copy(md, items[i].Metadata)
		md[MetaDateSource] = noFileTime
		items[i].Metadata = md
	}
}

// withDate returns the metadata of a passage of source with its date: the one stated
// for it, else the one in the name of its file, else the one in the properties of the
// file (made, which may be nil), else the time written, at which the file was last
// written (0 for a passage that is not from a file: now). A name that states a
// month without a day takes the day from properties of that month. A passage of a file
// that was only just written (WithoutFileTimes) has no date when only that time is left.
// md is not changed.
func withDate(md map[string]any, source string, writtenNS int64, made func() time.Time) map[string]any {
	date, from := passageDate(md), DateFromDocument
	if date != "" && md[MetaDateSource] != nil {
		return md
	}
	if date == "" {
		if _, has := md[MetaDate]; has {
			return md // not a date of ours: left as its writer meant it
		}
		var props time.Time
		if made != nil {
			props = made()
		}
		if named, ok := store.NameDate(source); ok {
			date, from = named, DateFromName
			if n, _ := store.ReadName(source); n.Day == 0 && props.Year() == n.Year && int(props.Month()) == n.Month {
				date, from = props.Format(dateWithClock), DateFromProps
			}
		} else if !props.IsZero() {
			date, from = props.Format(dateWithClock), DateFromProps
		} else if md[MetaDateSource] == noFileTime {
			out := maps.Clone(md)
			delete(out, MetaDateSource)
			return out
		} else if writtenNS != 0 {
			date, from = time.Unix(0, writtenNS).Format(dateWithClock), DateFromFile
		} else {
			date, from = time.Now().Format(dateWithClock), DateFromAdding
		}
	}
	out := make(map[string]any, len(md)+2)
	for k, v := range md {
		out[k] = v
	}
	out[MetaDate], out[MetaDateSource] = date, from
	return out
}

// Dated is ", dated 2026-12-15 10:00" for a passage of a document that has a date, and
// "" for source code and for a passage without one. It goes into the header of a
// passage in the context of a model, which can then tell the newer document from the
// older one.
func (r SearchResult) Dated() string {
	d := passageDate(r.Metadata)
	if d == "" || !isDocumentPassage(r.Metadata) {
		return ""
	}
	return ", dated " + strings.Replace(d, "T", " ", 1)
}

// DateNote is a line with the date of the document of a result and where it is
// from, or "" for source code and for a result without a date.
func (r SearchResult) DateNote() string {
	d := passageDate(r.Metadata)
	if d == "" || !isDocumentPassage(r.Metadata) {
		return ""
	}
	from, _ := r.Metadata[MetaDateSource].(string)
	switch from {
	case DateFromDocument:
		from = " (stated in the document)"
	case DateFromName:
		from = " (from the file name)"
	case DateFromProps:
		from = " (in the properties of the file)"
	case DateFromFile:
		from = " (file last written)"
	case DateFromAdding:
		from = " (added)"
	default:
		from = ""
	}
	return "Date: " + strings.Replace(d, "T", " ", 1) + from
}
