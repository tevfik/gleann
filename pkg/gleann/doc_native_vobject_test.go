package gleann

import (
	"github.com/tevfik/gleann/modules/chunking"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func extractText(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	n := NewNativeExtractor()
	if !n.CanRead(path) {
		t.Fatalf("CanRead(%s) = false", name)
	}
	text, err := n.Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	return chunking.WithoutDateMarks(text) // TestReadersStateDates has the marks
}

func wantAll(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("no %q in:\n%s", w, text)
		}
	}
}

// utcAsHere is a time in UTC as a calendar without a time zone shows it on this machine.
func utcAsHere(y, m, d, h, min int) string {
	t := time.Date(y, time.Month(m), d, h, min, 0, 0, time.UTC).Local()
	if name, _ := t.Zone(); name == "UTC" {
		return t.Format(eventMinutes) + " UTC"
	}
	return t.Format(eventMinutes)
}

func TestExtractCalendar(t *testing.T) {
	text := extractText(t, "home.ics", strings.ReplaceAll(`BEGIN:VCALENDAR
X-WR-CALNAME:Family
BEGIN:VTIMEZONE
TZID:Europe/Istanbul
BEGIN:STANDARD
DTSTART:20160907T000000
END:STANDARD
END:VTIMEZONE
BEGIN:VEVENT
DTSTART;TZID=Europe/Istanbul:20260914T143000
DTEND;TZID=Europe/Istanbul:20260914T150000
SUMMARY:Diş hekimi
LOCATION:Kadıköy\, Moda Cad. 5
DESCRIPTION:Röntgen getir.\nAç gelme\; su iç
 ilebilir.
ORGANIZER;CN="Kaya: Klinik":mailto:klinik@example.com
ATTENDEE:mailto:ali@example.com
UID:1
BEGIN:VALARM
DESCRIPTION:This is an event reminder
END:VALARM
END:VEVENT
BEGIN:VEVENT
DTSTART;VALUE=DATE:20260801
DTEND;VALUE=DATE:20260816
SUMMARY:Holiday
DESCRIPTION:<p>Hotel <b>booked</b></p>
END:VEVENT
BEGIN:VEVENT
DTSTART;VALUE=DATE:20260514
DTEND;VALUE=DATE:20260515
RRULE:FREQ=YEARLY
SUMMARY:Birthday
END:VEVENT
BEGIN:VEVENT
DTSTART:20260914T113000Z
STATUS:CANCELLED
SUMMARY:Call
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n"))
	wantAll(t, text, "Family", "## Diş hekimi\n\n- Date: 2026-09-14 14:30 - 15:00\n- Place: Kadıköy, Moda Cad. 5\n- Organizer: Kaya: Klinik\n- With: ali@example.com\n\nRöntgen getir.\nAç gelme; su içilebilir.\n",
		"- Date: 2026-08-01 - 2026-08-15\n", "Hotel booked\n", "- Date: 2026-05-14\n- Repeats: yearly\n", "- Date: "+utcAsHere(2026, 9, 14, 11, 30)+"\n- Status: cancelled\n")
	if strings.Contains(text, "reminder") || strings.Contains(text, "2016") {
		t.Errorf("reminder or time zone in the text:\n%s", text)
	}
}

// TestExtractDamagedCalendar: a wrong line costs an event at most, not the calendar.
func TestExtractDamagedCalendar(t *testing.T) {
	for name, content := range map[string]string{
		"ends too many": "BEGIN:VEVENT\nSUMMARY:A\nEND:VALARM\nEND:VALARM\nEND:VEVENT\nBEGIN:VEVENT\nSUMMARY:B\nEND:VEVENT\nEND:VCALENDAR\n",
		"no end":        "BEGIN:VEVENT\nSUMMARY:A\nBEGIN:VEVENT\nSUMMARY:B\nBEGIN:VALARM\nSUMMARY:C\nEND:VEVENT\nEND:VCALENDAR\n",
		"end of all":    "BEGIN:VEVENT\nSUMMARY:A\nEND:VCALENDAR\nSUMMARY:C\nBEGIN:VEVENT\nSUMMARY:B\nEND:VEVENT\n",
		"cut off":       "BEGIN:VEVENT\nSUMMARY:A\nEND:VEVENT\nBEGIN:VEVENT\nSUMMARY:B\n",
	} {
		if text := extractText(t, "a.ics", "BEGIN:VCALENDAR\n"+content); text != "# a.ics\n\n## A\n\n\n## B\n\n\n" {
			t.Errorf("%s: %q", name, text)
		}
	}
	text := extractText(t, "a.ics", "BEGIN:VCALENDAR\nBEGIN:VEVENT\nATTENDEE;CN=\"Kaya; Ali\";ROLE=CHAIR:mailto:ali@example.com\nEND:VEVENT\n")
	wantAll(t, text, "- With: Kaya; Ali\n")

	start := time.Now()
	extractText(t, "b.vcf", "BEGIN:VCARD\nTEL"+strings.Repeat(";TYPE=a", 200_000)+":1\nEND:VCARD\n")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("many parameters took %v", d)
	}
}

func TestExtractContacts(t *testing.T) {
	text := extractText(t, "people.vcf", strings.ReplaceAll(`BEGIN:VCARD
VERSION:2.1
N;CHARSET=UTF-8;ENCODING=QUOTED-PRINTABLE:=59=C4=B1=6C=6D=61=7A;=C5=9E=75=6C=65;;;
TEL;CELL:05321112233
NOTE;CHARSET=UTF-8;ENCODING=QUOTED-PRINTABLE:Kap=C4=B1 =
kodu 12
PHOTO;ENCODING=BASE64;JPEG:/9j/4AAQSkZJRg
 ABAQAAAQABAAD
END:VCARD
BEGIN:VCARD
VERSION:3.0
FN:Ali Kaya
N:Kaya;Ali;;;
ORG:Kaya Tesisat;Servis
item1.TEL;type=WORK;type=VOICE:+90 216 111 22 33
item1.X-ABLabel:Work
ADR;TYPE=HOME:;;Moda Cad. 5;Kadıköy;İstanbul;34710;
BDAY:19800514
END:VCARD
BEGIN:VCARD
VERSION:4.0
FN:Ayşe Demir
BDAY:--0903
TEL;VALUE=uri:tel:+90-532-111
END:VCARD
BEGIN:VCARD
TEL:112
END:VCARD
`, "\n", "\r\n"))
	wantAll(t, text, "## Şule Yılmaz\n\n- Phone: 05321112233 (cell)\n\nKapı kodu 12\n",
		"## Ali Kaya\n\n- Company: Kaya Tesisat, Servis\n- Phone: +90 216 111 22 33 (work)\n- Address: Moda Cad. 5, Kadıköy, İstanbul, 34710\n- Birthday: 1980-05-14\n",
		"- Phone: +90-532-111\n- Birthday: 3 September (3 Eylül)\n", "## 112\n")
	if strings.Contains(text, "9j/4") || strings.Contains(text, "ABAQ") {
		t.Errorf("a picture in the text:\n%s", text)
	}
}

func TestExtractMailbox(t *testing.T) {
	long := strings.Repeat("uzun satır ", 9000) // longer than the reading buffer
	text := extractText(t, "Inbox.mbox", `From 123@xxx Mon Sep 14 07:00:00 +0000 2026
From: Ali <ali@example.com>
Subject: =?utf-8?B?S29tYmkgYmFrxLFtxLE=?=
Date: Mon, 14 Sep 2026 10:00:00 +0300
Content-Type: text/plain; charset=utf-8
Content-Transfer-Encoding: base64

UGVyxZ9lbWJlIGdlbGVjZcSfaW0u

From - Tue Sep 15 10:00:00 2026
X-Mozilla-Status: 0009
Subject: Deleted

Not to be found.

From - Tue Sep 15 10:00:00 2026
X-Mozilla-Status: 0001
Subject: Second

>From the start it was clear.
From here on, too.

From Ankara we go on.
`+long+`end of line
`)
	wantAll(t, text, "## Kombi bakımı\n\n- From: Ali <ali@example.com>\n- Date: 2026-09-14 10:00 +0300\n\nPerşembe geleceğim.\n",
		"## Second\n", "\nFrom the start it was clear.\nFrom here on, too.\n\nFrom Ankara we go on.\n", "satır end of line")
	if strings.Contains(text, "Not to be found") || strings.Count(text, "## ") != 2 {
		t.Errorf("deleted or split messages:\n%.600s", text)
	}
}

// TestExtractMailboxWithoutEmptyLines: some programs put none between messages.
func TestExtractMailboxWithoutEmptyLines(t *testing.T) {
	text := extractText(t, "a.mbox", `From - Mon Sep 14 10:00:00 2026
Subject: First

One.
From Ankara we left on 10:00 of May 2026
and came back.
From - Tue Sep 15 10:00:00 2026
Subject: Second

Two.
`)
	wantAll(t, text, "## First\n", "One.\nFrom Ankara we left on 10:00 of May 2026\nand came back.\n", "## Second\n\nTwo.\n")
}

// TestCanReadByContent: other files have the same extensions.
func TestCanReadByContent(t *testing.T) {
	for name, content := range map[string]string{
		"genes.vcf": "##fileformat=VCFv4.2\n#CHROM\tPOS\n", "a.ics": "notes\n", "b.mbox": "", "c.mbox": "Fromage\n",
		"d.mbox": "From the desk of Ali\n\nNotes\n",
	} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if NewNativeExtractor().CanRead(path) {
			t.Errorf("CanRead(%s) = true", name)
		}
	}
}

// TestMailAttachmentsByContent: an invoice, an invitation and a contact in a mail.
func TestMailAttachmentsByContent(t *testing.T) {
	part := func(name, content string) string {
		return "--x\nContent-Type: application/octet-stream; name=\"" + name + "\"\nContent-Disposition: attachment; filename=\"" + name + "\"\n\n" + content + "\n"
	}
	text := extractText(t, "bill.eml", "Subject: Your bill\nContent-Type: multipart/mixed; boundary=x\n\n"+
		part("bill.xml", ublXML("Invoice", "TR1.2", "<cbc:ID>A1</cbc:ID>"))+
		part("invite.ics", "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20260914T143000\nSUMMARY:Handover\nEND:VEVENT\nEND:VCALENDAR")+
		part("ali.vcf", "BEGIN:VCARD\nFN:Ali Kaya\nTEL:112\nEND:VCARD")+
		part("pom.xml", "<project>secret build</project>")+
		"--x--\n")
	wantAll(t, text, "## Attachment: bill.xml\n\n## Fatura A1", "## Handover\n\n- Date: 2026-09-14 14:30\n", "## Ali Kaya\n\n- Phone: 112\n", "## Attachment: pom.xml\n")
	if strings.Contains(text, "secret build") {
		t.Errorf("other XML is read:\n%s", text)
	}
}
