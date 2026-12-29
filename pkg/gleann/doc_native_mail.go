package gleann

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/base64"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/modules/chunking"
)

// ── Saved e-mail (.eml, .mbox) and web pages saved as one file (.mht) ─
// Most of their text is encoded: read as plain text, "ödeme" is "w7ZkZW1l".

// maxMailDepth limits the messages inside messages that are read.
const maxMailDepth = 8

// mailHeaders are the headers that are part of the text, in their order.
var mailHeaders = []string{"Subject", "From", "To", "Cc", "Date"}

type mailReader struct {
	b      strings.Builder
	words  mime.WordDecoder
	titled bool // the subject is the title of the section
}

func (n *NativeExtractor) extractMail(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	r := newMailReader()
	r.b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	if !r.message(data, 0) {
		r.block(textenc.Decode(data)) // no e-mail: its text as it is
	}
	return r.b.String(), nil
}

// mailStart is the line before each message of a mailbox:
// "From ali@example.com Mon Sep 14 10:00:00 2026".
var mailStart = regexp.MustCompile(`^From \S+.* \d\d:\d\d(:\d\d)? .*\d{4}\s*$`)

// mailHeader is how the line after it starts.
var mailHeader = regexp.MustCompile(`^>?[A-Za-z][\w-]*:`)

const (
	// maxMailSize limits one message of a mailbox that is read.
	maxMailSize = 64 << 20
	// maxMailboxText limits the text of a mailbox, which is kept in memory.
	maxMailboxText = 256 << 20
)

// extractMailbox reads a mailbox (.mbox), as Google Takeout, Thunderbird and Apple
// Mail write it, message by message: with its attachments a mailbox can be larger
// than the memory.
func (n *NativeExtractor) extractMailbox(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	r := newMailReader()
	r.b.WriteString("# " + filepath.Base(filePath) + "\n\n")

	var message []byte
	flush := func() {
		if len(message) > 0 {
			r.mailboxMessage(message)
		}
		message = message[:0]
	}
	in := bufio.NewReaderSize(f, 1<<16)
	blank, whole := true, true // the line before was empty, and it was a whole line
	for {
		line, err := in.ReadSlice('\n')
		start := whole && mailStart.Match(line)
		if start && !blank { // some programs leave out the empty line before it
			line = bytes.Clone(line) // Peek may move what it points to
			next, _ := in.Peek(64)
			start = mailHeader.Match(next)
		}
		if start {
			flush()
			if r.b.Len() > maxMailboxText {
				log.Printf("%s: only the first %d MB of its text are read; split the mailbox to index all of it", filePath, maxMailboxText>>20)
				return r.b.String(), nil
			}
		} else {
			if quoted := bytes.TrimLeft(line, ">"); whole && len(quoted) < len(line) && bytes.HasPrefix(quoted, []byte("From ")) {
				line = line[1:] // such a line inside a message has a > before it
			}
			if len(message)+len(line) <= maxMailSize {
				message = append(message, line...)
			}
		}
		if err == nil || err == bufio.ErrBufferFull {
			blank = whole && len(bytes.TrimRight(line, "\r\n")) == 0
			whole = err == nil
			continue
		}
		flush()
		if err != io.EOF {
			return "", err
		}
		return r.b.String(), nil
	}
}

// mailboxMessage writes a message of a mailbox as a section with its subject.
func (r *mailReader) mailboxMessage(data []byte) {
	m, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return
	}
	// Thunderbird keeps deleted messages in the file until it is compacted.
	if status, err := strconv.ParseUint(m.Header.Get("X-Mozilla-Status"), 16, 32); err == nil && status&8 != 0 {
		return
	}
	r.block("## " + cmp.Or(strings.Join(strings.Fields(r.header(m.Header.Get("Subject"))), " "), "-"))
	r.titled = true
	r.message(data, 0)
}

func newMailReader() *mailReader {
	r := &mailReader{}
	r.words.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		b, err := io.ReadAll(in)
		return strings.NewReader(textenc.DecodeAs(b, label)), err
	}
	return r
}

func (r *mailReader) block(text string) {
	if text = strings.TrimSpace(text); text != "" {
		r.b.WriteString(text + "\n\n")
	}
}

// message writes one message. It returns false when data is none.
func (r *mailReader) message(data []byte, depth int) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	data = bytes.TrimLeft(data, "\r\n")
	if bytes.HasPrefix(data, []byte("From ")) { // the line a mailbox puts before a message
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	m, err := mail.ReadMessage(bufio.NewReader(bytes.NewReader(data)))
	if err != nil || len(m.Header) == 0 {
		return false
	}
	var head []string
	for _, name := range mailHeaders {
		v := strings.Join(strings.Fields(r.header(m.Header.Get(name))), " ")
		if name == "Date" { // in digits a date is found by the month in either language
			if t, err := mail.ParseDate(v); err == nil {
				v = t.Format("2006-01-02 15:04 -0700")
				if depth == 0 { // the date of the message, as a field of the index
					head = append([]string{chunking.DateMark(t.Local(), true)}, head...)
				}
			}
		}
		if v != "" && (name != "Subject" || !r.titled) {
			head = append(head, "- "+name+": "+v)
		}
	}
	r.titled = false // of attached messages it is not
	r.block(strings.Join(head, "\n"))
	r.part(textproto.MIMEHeader(m.Header), m.Body, depth)
	return true
}

func (r *mailReader) header(v string) string {
	if out, err := r.words.DecodeHeader(v); err == nil {
		return out
	}
	return textenc.Decode([]byte(v))
}

// part writes the text of one part and what is in it. A part that ends too
// early, as in a cut-off file, gives what is there.
func (r *mailReader) part(h textproto.MIMEHeader, body io.Reader, depth int) {
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil && kind == "" || !strings.Contains(kind, "/") {
		kind = "text/plain"
	}
	if strings.HasPrefix(kind, "multipart/") {
		before, data := r.b.Len(), []byte(nil)
		if depth < maxMailDepth {
			data, _ = io.ReadAll(body)
			r.multipart(kind, multipart.NewReader(bytes.NewReader(data), params["boundary"]), depth+1)
		}
		// Damaged parts: their source, unless it is encoded.
		if depth == 0 && r.b.Len() == before && !bytes.Contains(bytes.ToLower(data), []byte("base64")) {
			r.block(textenc.DecodeAs(data, params["charset"]))
		}
		return
	}

	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	}
	data, _ := io.ReadAll(body)

	disposition, dparams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := dparams["filename"]
	if name == "" {
		name = params["name"]
	}
	name = filepath.Base(strings.ReplaceAll(r.header(name), `\`, "/"))
	attached := disposition == "attachment" || name != "." && kind != "text/plain" && kind != "text/html"
	switch {
	case kind == "message/rfc822":
		if depth < maxMailDepth {
			r.block("## Attached message")
			r.message(data, depth+1)
		}
	case strings.HasPrefix(kind, "image/") && disposition != "attachment": // a logo in the text
	case attached:
		r.attachment(name, data, depth)
	case kind == "text/html":
		if params["charset"] == "" {
			params = map[string]string{"charset": textenc.HTMLCharset(data)}
		}
		r.block(htmlBody(textenc.DecodeAs(data, params["charset"])))
	case kind == "text/plain":
		r.block(textenc.DecodeAs(data, params["charset"]))
	}
}

// multipart writes the parts of a message. Alternatives are the same text in
// several formats: the last one that has any is written, which is the richest.
func (r *mailReader) multipart(kind string, parts *multipart.Reader, depth int) {
	best := ""
	for {
		p, err := parts.NextRawPart()
		if err != nil {
			break
		}
		if kind != "multipart/alternative" {
			r.part(p.Header, p, depth)
			continue
		}
		alt := &mailReader{words: r.words}
		alt.part(p.Header, p, depth)
		if alt.b.Len() > 0 {
			best = alt.b.String()
		}
	}
	r.block(best)
}

// attachment writes the name of an attached file and the text of one that a
// built-in reader can read.
func (r *mailReader) attachment(name string, data []byte, depth int) {
	if name == "." || name == "/" {
		return
	}
	r.block("## Attachment: " + name)
	ext := strings.ToLower(filepath.Ext(name))
	n := NewNativeExtractor()
	switch {
	case ext == ".eml" || ext == ".msg":
		if depth < maxMailDepth && (ext == ".eml" && !r.message(data, depth+1) || ext == ".msg" && r.outlook(data, depth+1) != nil) {
			r.block(textenc.Decode(data))
		}
		return
	case !n.CanHandle(ext) && !readByContent[ext] || len(data) == 0:
		return
	}
	dir, err := os.MkdirTemp("", "gleann-mail-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "a"+ext)
	if os.WriteFile(file, data, 0o600) != nil {
		return
	}
	// One that cannot be read is still named.
	if !n.CanRead(file) {
		return
	}
	if text, err := n.Extract(file); err == nil {
		r.block(strings.TrimPrefix(text, "# a"+ext+"\n"))
	}
}
