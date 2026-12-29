package gleann

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/modules/chunking"
)

// ── Electronic invoices (UBL) ──────────────────────────────────
// The XML that e-Fatura in Turkey and Peppol in Europe send: invoices, credit
// notes and dispatch advices of the OASIS Universal Business Language. Between
// the tags and signatures of a file of 50 KB there are some twenty lines to read.

const ublNamespace = "urn:oasis:names:specification:ubl:schema:xsd:"

// ublDocuments are the documents read, with their names in English and Turkish.
var ublDocuments = map[string][2]string{
	"Invoice":        {"Invoice", "Fatura"},
	"CreditNote":     {"Credit note", "İade faturası"},
	"DespatchAdvice": {"Dispatch advice", "İrsaliye"},
}

// isUBL reports whether an XML file is such a document or an envelope with one, by
// its first tags. Schemas and settings name the documents too, but hold none.
func isUBL(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 8192)
	n, _ := io.ReadFull(f, head)
	if !bytes.Contains(head[:n], []byte(ublNamespace)) {
		return false
	}
	dec := xml.NewDecoder(bytes.NewReader(head[:n]))
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil } // tags are ASCII
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if start, ok := tok.(xml.StartElement); ok && ublDocuments[start.Name.Local][0] != "" && start.Name.Space == ublNamespace+start.Name.Local+"-2" {
			return true
		}
	}
}

type ublAmount struct {
	Value    string `xml:",chardata"`
	Currency string `xml:"currencyID,attr"`
}

func (a ublAmount) String() string {
	return strings.TrimSpace(strings.TrimSpace(a.Value) + " " + a.Currency)
}

type ublParty struct {
	IDs        []string `xml:"PartyIdentification>ID"`
	Name       string   `xml:"PartyName>Name"`
	LegalName  string   `xml:"PartyLegalEntity>RegistrationName"`
	FirstName  string   `xml:"Person>FirstName"`
	FamilyName string   `xml:"Person>FamilyName"`
	TaxOffice  string   `xml:"PartyTaxScheme>TaxScheme>Name"`
	Street     string   `xml:"PostalAddress>StreetName"`
	Building   string   `xml:"PostalAddress>BuildingNumber"`
	District   string   `xml:"PostalAddress>CitySubdivisionName"`
	City       string   `xml:"PostalAddress>CityName"`
	Country    string   `xml:"PostalAddress>Country>Name"`
}

func (p ublParty) String() string {
	parts := []string{cmp.Or(p.Name, p.LegalName, p.FirstName+" "+p.FamilyName)}
	parts = append(parts, p.IDs...)
	parts = append(parts, p.TaxOffice, p.Street+" "+p.Building, p.District, p.City, p.Country)
	return ublJoin(", ", parts...)
}

type ublLine struct {
	Item        string    `xml:"Item>Name"`
	Description string    `xml:"Item>Description"`
	Invoiced    string    `xml:"InvoicedQuantity"`
	Credited    string    `xml:"CreditedQuantity"`
	Delivered   string    `xml:"DeliveredQuantity"`
	Price       ublAmount `xml:"Price>PriceAmount"`
	Amount      ublAmount `xml:"LineExtensionAmount"`
}

type ublDocument struct {
	Customization string   `xml:"CustomizationID"`
	ID            string   `xml:"ID"`
	IssueDate     string   `xml:"IssueDate"`
	DueDate       string   `xml:"DueDate"`
	PaymentDue    string   `xml:"PaymentMeans>PaymentDueDate"`
	Notes         []string `xml:"Note"`
	Order         string   `xml:"OrderReference>ID"`
	Supplier      ublParty `xml:"AccountingSupplierParty>Party"`
	Sender        ublParty `xml:"DespatchSupplierParty>Party"`
	Customer      ublParty `xml:"AccountingCustomerParty>Party"`
	Receiver      ublParty `xml:"DeliveryCustomerParty>Party"`
	Accounts      []string `xml:"PaymentMeans>PayeeFinancialAccount>ID"`
	Taxes         []struct {
		Amount  ublAmount `xml:"TaxAmount"`
		Percent string    `xml:"Percent"`
		Rate    string    `xml:"TaxCategory>Percent"`
		Name    string    `xml:"TaxCategory>TaxScheme>Name"`
	} `xml:"TaxTotal>TaxSubtotal"`
	WithoutTax    ublAmount `xml:"LegalMonetaryTotal>TaxExclusiveAmount"`
	Payable       ublAmount `xml:"LegalMonetaryTotal>PayableAmount"`
	InvoiceLines  []ublLine `xml:"InvoiceLine"`
	CreditLines   []ublLine `xml:"CreditNoteLine"`
	DispatchLines []ublLine `xml:"DespatchLine"`
}

func (n *NativeExtractor) extractUBL(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		b, err := io.ReadAll(in)
		return strings.NewReader(textenc.DecodeAs(b, label)), err
	}
	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	found := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("reading invoice: %w", err)
		}
		// An envelope can hold several documents.
		start, ok := tok.(xml.StartElement)
		if !ok || !strings.HasPrefix(start.Name.Space, ublNamespace) || ublDocuments[start.Name.Local][0] == "" {
			continue
		}
		var doc ublDocument
		if err := dec.DecodeElement(&doc, &start); err != nil {
			return "", fmt.Errorf("reading invoice: %w", err)
		}
		found = true
		doc.write(&b, ublDocuments[start.Name.Local])
	}
	if !found {
		return "", errors.New("no invoice in the file")
	}
	return b.String(), nil
}

// write writes the document in Turkish when it follows the rules of Turkey, else
// in English.
func (d *ublDocument) write(b *strings.Builder, names [2]string) {
	label := func(en, tr string) string { return en }
	kind := names[0]
	if strings.HasPrefix(strings.TrimSpace(d.Customization), "TR") {
		label = func(en, tr string) string { return tr }
		kind = names[1]
	}
	field := func(name, value string) {
		if value = strings.Join(strings.Fields(value), " "); value != "" {
			b.WriteString("- " + name + ": " + value + "\n")
		}
	}
	b.WriteString("## " + ublJoin(" ", kind, d.ID) + "\n\n")
	issued := strings.TrimSpace(d.IssueDate)
	if t, err := time.Parse(time.DateOnly, issued[:min(len(issued), len(time.DateOnly))]); err == nil {
		b.WriteString(chunking.DateMark(t, false) + "\n") // the date of the invoice, as a field of the index
	}
	months := label("January February March April May June July August September October November December",
		"Ocak Şubat Mart Nisan Mayıs Haziran Temmuz Ağustos Eylül Ekim Kasım Aralık")
	field(label("Date", "Tarih"), ublDate(d.IssueDate, months))
	field(label("Due date", "Son ödeme"), ublDate(cmp.Or(d.DueDate, d.PaymentDue), months))
	field(label("Supplier", "Satıcı"), cmp.Or(d.Supplier.String(), d.Sender.String()))
	field(label("Customer", "Alıcı"), cmp.Or(d.Customer.String(), d.Receiver.String()))
	field(label("Order", "Sipariş"), d.Order)
	for _, account := range d.Accounts {
		field(label("Account", "Hesap"), account)
	}
	field(label("Total without tax", "Vergisiz tutar"), d.WithoutTax.String())
	for _, t := range d.Taxes {
		if rate := cmp.Or(t.Percent, t.Rate); rate != "" {
			t.Name += " " + strings.TrimSpace(rate) + " %"
		}
		field(cmp.Or(strings.TrimSpace(t.Name), label("Tax", "Vergi")), t.Amount.String())
	}
	field(label("To pay", "Ödenecek tutar"), d.Payable.String())

	rows := [][]string{{label("Item", "Mal veya hizmet"), label("Quantity", "Miktar"), label("Price", "Birim fiyat"), label("Amount", "Tutar")}}
	for _, lines := range [][]ublLine{d.InvoiceLines, d.CreditLines, d.DispatchLines} {
		for _, l := range lines {
			item := l.Item
			if l.Description != l.Item {
				item = ublJoin(", ", l.Item, l.Description)
			}
			rows = append(rows, []string{item, cmp.Or(l.Invoiced, l.Credited, l.Delivered), l.Price.String(), l.Amount.String()})
		}
	}
	b.WriteString("\n")
	for _, note := range d.Notes {
		if note = strings.Join(strings.Fields(note), " "); note != "" {
			b.WriteString(note + "\n\n")
		}
	}
	if len(rows) > 1 {
		for _, row := range rows {
			for i := range row {
				row[i] = csvCell.Replace(strings.Join(strings.Fields(row[i]), " "))
			}
		}
		b.WriteString(renderMarkdownTable(rows) + "\n")
	}
}

// ublDate writes a date with the name of its month next to it: it is asked for by
// that name.
func ublDate(date, months string) string {
	date = strings.TrimSpace(date)
	t, err := time.Parse(time.DateOnly, date[:min(len(date), len(time.DateOnly))])
	if err != nil {
		return date
	}
	return fmt.Sprintf("%s (%d %s %d)", t.Format(time.DateOnly), t.Day(), strings.Fields(months)[t.Month()-1], t.Year())
}

// ublJoin joins the parts that say something.
func ublJoin(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
