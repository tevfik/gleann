package gleann

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReadersStateDates: a reader that knows the date of a document writes it as a
// date mark, on the clock of this machine, so that the passages get it as a field.
func TestReadersStateDates(t *testing.T) {
	sent := time.Date(2026, 5, 14, 9, 30, 0, 0, time.UTC)
	local := sent.Local().Format("2006-01-02T15:04")
	inner := "__attach_version1.0_#00000000/__substg1.0_3701000D/"
	for _, c := range []struct {
		name    string
		content []byte
		want    []string // the marks, in the order of the text
	}{
		{"sent.msg", outlookFile(mailFields{"0037": "Offer", "1000": "See below.", "0039": sent}), []string{local}},
		{"received.msg", outlookFile(mailFields{"0037": "Offer", "1000": "See below.", "0E06": sent}), []string{local}},
		{"undated.msg", outlookFile(mailFields{"0037": "Offer", "1000": "See below."}), nil},
		// The date of a forwarded message is not the date of the message that holds it.
		{"forward.msg", outlookFile(mailFields{"0037": "Fwd: Offer", "1000": "See the attachment.",
			inner + "0037": "Offer", inner + "0039": sent, inner + "1000": "Our offer."}), nil},
		{"invoice.xml", []byte(ublXML("Invoice", "TR1.2", `<cbc:ID>ABC2026000000007</cbc:ID><cbc:IssueDate>2026-05-14</cbc:IssueDate>`)), []string{"2026-05-14"}},
		{"undated.xml", []byte(ublXML("Invoice", "TR1.2", `<cbc:ID>ABC2026000000008</cbc:ID>`)), nil},
		{"home.ics", []byte("BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20260514T093000Z\nSUMMARY:Call\nEND:VEVENT\n" +
			"BEGIN:VEVENT\nDTSTART:20260601T140000\nSUMMARY:Dentist\nEND:VEVENT\n" +
			"BEGIN:VEVENT\nDTSTART;VALUE=DATE:20260801\nSUMMARY:Holiday\nEND:VEVENT\nEND:VCALENDAR\n"),
			[]string{local, "2026-06-01T14:00", "2026-08-01"}},
	} {
		path := filepath.Join(t.TempDir(), c.name)
		if err := os.WriteFile(path, c.content, 0o600); err != nil {
			t.Fatal(err)
		}
		text, err := NewNativeExtractor().Extract(path)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got []string
		for _, line := range strings.Split(text, "\n") {
			if date, ok := strings.CutPrefix(strings.TrimSpace(line), "<!-- date: "); ok {
				got = append(got, strings.TrimSuffix(date, " -->"))
			}
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: marks %v, want %v\n%s", c.name, got, c.want, text)
		}
	}
}

// TestDateMarksStayOutOfTheDocumentGraph: the mark is a field of the passages; the
// sections and the summary of the document graph do not hold it.
func TestDateMarksStayOutOfTheDocumentGraph(t *testing.T) {
	res := MarkdownToPluginResult("# Inbox\n\n## First\n\n<!-- date: 2026-05-14T09:30 -->\n- Subject: First\n\nThe boiler is repaired on Thursday morning by the service.\n", "Inbox.mbox")
	if res == nil || len(res.Nodes) < 3 {
		t.Fatalf("result %+v", res)
	}
	for _, n := range res.Nodes {
		for key, v := range n.Data {
			if s, ok := v.(string); ok && strings.Contains(s, "<!-- date") {
				t.Errorf("%s %q holds the mark: %q", n.Type, key, s)
			}
		}
	}
}
