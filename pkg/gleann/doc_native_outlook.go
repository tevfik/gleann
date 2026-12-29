package gleann

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/richardlehane/mscfb"

	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/modules/chunking"
)

// ── Mail saved by Outlook (.msg) ───────────────────────────────
// A compound file: a storage with a stream per property (MS-OXMSG), and in it
// one storage for every recipient and attachment.

// compoundMagic starts a compound file, such as a .msg of Outlook. Other files
// named .msg, like the message definitions of ROS, are plain text.
var compoundMagic = []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")

var signedMail = regexp.MustCompile(`(?i)^content-type:\s*multipart/signed`)

func isCompoundFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(compoundMagic))
	_, err = io.ReadFull(f, head)
	return err == nil && bytes.Equal(head, compoundMagic)
}

func (n *NativeExtractor) extractOutlook(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	r := newMailReader()
	r.b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	if err := r.outlook(data, 0); err != nil {
		return "", err
	}
	return r.b.String(), nil
}

// maxStorages is more than a message has recipients and attachments. The library
// keeps the whole path of each, so storages in one another need memory by the square.
const maxStorages = 4096

// countStorages counts what looks like the entry of a storage in the directory of a
// compound file: 128 bytes with the length of a name, the kind and the color.
func countStorages(data []byte) (n int) {
	for ; len(data) >= 128; data = data[128:] {
		if length := data[64]; data[65] == 0 && length >= 4 && length <= 64 && length%2 == 0 && data[66] == 1 && data[67] <= 1 {
			n++
		}
	}
	return n
}

// outlook writes one message of Outlook.
func (r *mailReader) outlook(data []byte, depth int) error {
	if countStorages(data) > maxStorages {
		return errors.New("reading Outlook message: it has too many parts")
	}
	doc, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("reading Outlook message: %w", err)
	}
	root := &outlookStorage{streams: map[string][]byte{}, inner: map[string]*outlookStorage{}}
	left := int64(len(data)) // streams that share their place in the file must not fill the memory
	for f, err := doc.Next(); err == nil && left > 0; f, err = doc.Next() {
		if f.FileInfo().IsDir() || f.Size > int64(len(data)) {
			continue
		}
		at := root
		for _, name := range f.Path {
			at = at.storage(name)
		}
		b, _ := io.ReadAll(io.LimitReader(f, left)) // of a damaged stream, what is there
		left -= int64(len(b))
		at.streams[f.Name] = b
	}
	if len(root.streams) == 0 {
		return errors.New("reading Outlook message: it is empty")
	}
	r.outlookMessage(root, depth)
	return nil
}

// Properties of a message, a recipient or an attachment (MS-OXPROPS).
const (
	msgSubject       = 0x0037
	msgSentTime      = 0x0039
	msgSenderName    = 0x0C1A
	msgSenderAddress = 0x0C1F // of the kind of the mail server; not always an e-mail address
	msgSenderSMTP    = 0x5D01
	msgDisplayCc     = 0x0E03
	msgDisplayTo     = 0x0E04
	msgReceivedTime  = 0x0E06
	msgBody          = 0x1000
	msgHTML          = 0x1013
	msgCodePage      = 0x3FFD
	msgHTMLCodePage  = 0x3FDE

	recipientKind = 0x0C15 // 1: To, 2: Cc
	recipientName = 0x3001
	recipientSMTP = 0x39FE
	recipientAddr = 0x3003

	attachmentData      = 0x3701
	attachmentShortName = 0x3704
	attachmentLongName  = 0x3707
	attachmentMIME      = 0x370E
	attachmentContentID = 0x3712
)

// outlookStorage is one storage of a compound file.
type outlookStorage struct {
	streams map[string][]byte
	inner   map[string]*outlookStorage
}

func (s *outlookStorage) storage(name string) *outlookStorage {
	in := s.inner[name]
	if in == nil {
		in = &outlookStorage{streams: map[string][]byte{}, inner: map[string]*outlookStorage{}}
		s.inner[name] = in
	}
	return in
}

// each returns the storages whose name starts with prefix, in order.
func (s *outlookStorage) each(prefix string) []*outlookStorage {
	var names []string
	for name := range s.inner {
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	out := make([]*outlookStorage, len(names))
	for i, name := range names {
		out[i] = s.inner[name]
	}
	return out
}

func (s *outlookStorage) data(property int, kind string) []byte {
	return s.streams[fmt.Sprintf("__substg1.0_%04X%s", property, kind)]
}

// fixed is a property of eight bytes or less; 0 when it is not set.
func (s *outlookStorage) fixed(property uint32) uint64 {
	p := s.streams["__properties_version1.0"]
	// Entries of 16 bytes follow a header of 32, 24 or 8, whose own values are
	// small counters.
	for p = p[len(p)%16:]; len(p) >= 16; p = p[16:] {
		if binary.LittleEndian.Uint32(p)>>16 == property {
			return binary.LittleEndian.Uint64(p[8:])
		}
	}
	return 0
}

// text is a property of text, stored as UTF-16 or in the code page of the message.
func (s *outlookStorage) text(property int, charset string) string {
	if b := s.data(property, "001F"); len(b) > 0 {
		units := make([]uint16, len(b)/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(b[2*i:])
		}
		return strings.TrimRight(string(utf16.Decode(units)), "\x00")
	}
	return strings.TrimRight(textenc.DecodeAs(s.data(property, "001E"), charset), "\x00")
}

// codePage is the name of a Windows code page; "" for one that says nothing.
func codePage(n uint64) string {
	switch n &= 0xffffffff; {
	case n == 65001:
		return "utf-8"
	case n >= 1250 && n <= 1258:
		return fmt.Sprintf("windows-%d", n)
	case n > 28590 && n <= 28606:
		return fmt.Sprintf("iso-8859-%d", n-28590)
	case n == 932:
		return "shift_jis"
	case n == 936:
		return "gbk"
	case n == 949:
		return "euc-kr"
	case n == 950:
		return "big5"
	}
	return ""
}

func (r *mailReader) outlookMessage(m *outlookStorage, depth int) {
	charset := codePage(m.fixed(msgCodePage))
	var to, cc []string
	for _, who := range m.each("__recip_version1.0_") {
		addr := who.text(recipientSMTP, charset)
		if addr == "" {
			addr = who.text(recipientAddr, charset)
		}
		switch p := person(who.text(recipientName, charset), addr); who.fixed(recipientKind) & 0xf {
		case 1:
			to = append(to, p)
		case 2:
			cc = append(cc, p)
		}
	}
	if len(to) == 0 {
		to = []string{m.text(msgDisplayTo, charset)}
	}
	if len(cc) == 0 {
		cc = []string{m.text(msgDisplayCc, charset)}
	}
	sender := m.text(msgSenderSMTP, charset)
	if sender == "" {
		sender = m.text(msgSenderAddress, charset)
	}
	sent := m.fixed(msgSentTime)
	if sent == 0 {
		sent = m.fixed(msgReceivedTime)
	}
	values := []string{m.text(msgSubject, charset), person(m.text(msgSenderName, charset), sender), strings.Join(to, ", "), strings.Join(cc, ", "), windowsTime(sent)}
	var head []string
	if sent != 0 && depth == 0 {
		head = append(head, chunking.DateMark(windowsClock(sent).Local(), true))
	}
	for i, name := range mailHeaders {
		if v := strings.Join(strings.Fields(values[i]), " "); v != "" {
			head = append(head, "- "+name+": "+v)
		}
	}
	r.block(strings.Join(head, "\n"))

	attached, before := m.each("__attach_version1.0_"), r.b.Len()
	if len(attached) == 1 && depth < maxMailDepth {
		// A signed message: one attachment holds all of it as the e-mail it was.
		if b := attached[0].data(attachmentData, "0102"); signedMail.Match(b) && r.message(b, depth+1) && r.b.Len() > before {
			return
		}
	}
	if html := m.data(msgHTML, "0102"); len(html) > 0 {
		label := codePage(m.fixed(msgHTMLCodePage))
		if label == "" {
			label = textenc.HTMLCharset(html)
		}
		r.block(htmlBody(textenc.DecodeAs(html, label)))
	}
	if r.b.Len() == before {
		r.block(strings.ReplaceAll(m.text(msgBody, charset), "\r\n", "\n"))
	}

	for _, a := range attached {
		if in := a.inner[fmt.Sprintf("__substg1.0_%04X000D", attachmentData)]; in != nil {
			if len(in.streams) > 0 && in.streams["__properties_version1.0"] != nil && depth < maxMailDepth {
				r.block("## Attached message")
				r.outlookMessage(in, depth+1)
			}
			continue
		}
		kind := a.text(attachmentMIME, charset)
		if strings.HasPrefix(kind, "image/") && a.text(attachmentContentID, charset) != "" {
			continue // a logo in the text
		}
		name := a.text(attachmentLongName, charset)
		if name == "" {
			name = a.text(attachmentShortName, charset)
		}
		r.attachment(filepath.Base(strings.ReplaceAll(name, `\`, "/")), a.data(attachmentData, "0102"), depth)
	}
}

// person writes a name and an e-mail address like the header of an e-mail.
func person(name, address string) string {
	name = strings.Trim(name, `'" `)
	switch {
	case !strings.Contains(address, "@"), strings.EqualFold(name, address):
		return name
	case name == "":
		return address
	}
	return name + " <" + address + ">"
}

// windowsClock is a time counted in 100 ns since 1601, in UTC; the zero time for none.
func windowsClock(t uint64) time.Time {
	const to1970 = 116444736000000000
	if t <= to1970 {
		return time.Time{}
	}
	return time.Unix(0, 0).UTC().Add(time.Duration(t-to1970) * 100)
}

// windowsTime writes such a time; "" for none.
func windowsTime(t uint64) string {
	if t := windowsClock(t); !t.IsZero() {
		return t.Format("2006-01-02 15:04 UTC")
	}
	return ""
}
