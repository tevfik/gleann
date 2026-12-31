package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SearchPlan is what a question says about the time of the documents it asks for:
// "my latest internet invoice" is the newest of the documents with "internet invoice",
// "the meetings of last month" are those dated in a month. No passage says of itself
// that it is the latest, and the words "last month" are in none, so a search for the
// words of such a question finds something else. The plan is read by a language
// model, which knows what the words of a question mean in any language; the search
// itself only filters and orders by the dates of the documents (SearchConfig.DateFrom,
// DateTo, Order).
type SearchPlan struct {
	// Query are the words to search for: the question without those about time.
	Query string `json:"query"`
	// From and To limit the dates of the documents (ParseDateBound).
	From string `json:"from"`
	To   string `json:"to"`
	// Order is OrderNewest or OrderOldest for a question for the latest or the
	// first one.
	Order string `json:"order"`
	// Ext are the file types of a question for one kind of file: eml, msg and mbox
	// for mails, ics for appointments.
	Ext []string `json:"ext"`

	// asked is the question the plan was made for (PlanSearch).
	asked string
}

// ByDate reports whether the plan limits or orders the documents by date. A plan
// that does not leaves the search of the question as it is.
func (p SearchPlan) ByDate() bool { return p.From != "" || p.To != "" || p.Order != "" }

// Options are the options of the search that the plan asks for.
func (p SearchPlan) Options() []SearchOption {
	if !p.ByDate() {
		return nil
	}
	opts := []SearchOption{WithDates(p.From, p.To), WithOrder(p.Order), WithFilledTime(), func(c *SearchConfig) { c.Asked = p.asked }}
	if len(p.Ext) > 0 {
		opts = append(opts, func(c *SearchConfig) {
			if c.FilterLogic != "or" || len(c.MetadataFilters) == 0 {
				c.MetadataFilters = append(c.MetadataFilters[:len(c.MetadataFilters):len(c.MetadataFilters)],
					MetadataFilter{Field: "ext", Operator: OpIn, Value: p.Ext})
			}
		})
	}
	return opts
}

// limits names what the plan limits the documents to.
func (p SearchPlan) limits() string {
	var parts []string
	switch {
	case p.From != "" && p.To != "":
		parts = append(parts, "dated from "+p.From+" to "+p.To)
	case p.From != "":
		parts = append(parts, "dated from "+p.From+" on")
	case p.To != "":
		parts = append(parts, "dated up to "+p.To)
	}
	if len(p.Ext) > 0 {
		parts = append(parts, "files "+strings.Join(p.Ext, " "))
	}
	return strings.Join(parts, ", ")
}

// Note is what the model that answers has to know about passages that were searched by
// this plan: which time they are limited to and in which order they come. Without it a
// small model counts "last month" again, and differently, or does not see that the
// first passage is the oldest document.
func (p SearchPlan) Note() string {
	var b strings.Builder
	if limits := p.limits(); limits != "" {
		b.WriteString(" The question asks for a time or a kind of document: the passages below are only from documents " + limits + ".")
	}
	switch p.Order {
	case OrderNewest:
		b.WriteString(" They are in the order of the dates of their documents, the newest first: [1] is from the newest document found for the question.")
	case OrderOldest:
		b.WriteString(" They are in the order of the dates of their documents, the oldest first: [1] is from the oldest document found for the question.")
	}
	if b.Len() == 0 {
		return ""
	}
	return "Note:" + b.String()
}

// FallbackNote is what the model that answers has to know when the search by this plan
// could not answer and the question was searched as typed instead: the passages it
// gets are not limited to the time the question asks for. undated says that the index
// has no dates. It is "" when searching as typed would find nothing else: a plan that
// only orders has had every passage with the words of the question.
func (p SearchPlan) FallbackNote(undated bool) string {
	switch {
	case undated:
		return "Note: the search does not know the dates of these documents, so the passages below are not limited to the time the question asks for and not in the order of time."
	case p.limits() != "":
		return "Note: nothing was found with the limits that the question seems to set (" + p.limits() + "). The passages below are without these limits; their dates are in their headers."
	}
	return ""
}

// SearchByPlan searches a question by its plan (planned) and, when that cannot answer,
// as it was typed (typed). It cannot answer when it finds nothing, or when the index
// was built before documents had dates. The plan is a model's reading of the question
// and can be wrong: a year that the question is about is not the time the documents
// are from, and then "nothing found" would be the wrong answer. When the plan is right
// and nothing is from that time, the model has to know that the passages it gets are
// from another time. note belongs in front of the passages: Note when the plan
// answered, FallbackNote when the question was searched as typed.
func SearchByPlan(plan SearchPlan, planned, typed func() ([]SearchResult, error)) (results []SearchResult, note string, err error) {
	results, err = planned()
	undated := errors.Is(err, ErrNoDates)
	if !undated && err != nil {
		return nil, "", err
	}
	if !undated && len(results) > 0 {
		return results, plan.Note(), nil
	}
	if note = plan.FallbackNote(undated); note == "" {
		return results, "", nil
	}
	if results, err = typed(); err != nil || len(results) == 0 {
		return results, "", err
	}
	return results, note, nil
}

// SearchPlanner reads the SearchPlan of a question. earlier are the questions before
// it in a conversation, which "and the one before that?" refers to, and now is the
// time that "last month" is counted from.
type SearchPlanner interface {
	Plan(ctx context.Context, question string, earlier []string, now time.Time) (SearchPlan, error)
}

const (
	// planTimeout bounds the wait for a plan: the search works without it.
	planTimeout = 30 * time.Second
	// planMaxQuestion: a longer question is most likely a pasted text.
	planMaxQuestion = translateMaxQuery
	// planEarlier is how many earlier questions the model sees.
	planEarlier = 2
)

// PlanPrompt is the instruction that has a model write the SearchPlan of a question.
// It carries the dates that words like "last week" stand for on the day of now: the
// model does not know what day it is, and small models count days badly. The examples
// are what makes a small model notice such words at all (RFC 021 §4: 20 of 32 plans
// right without them, 30 with them, and 27 against 34 of 36 on questions the prompt
// was not written with); they are in two languages, and the model carries them over
// to others.
func PlanPrompt(question string, earlier []string, now time.Time) string {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	date := func(t time.Time) string { return t.Format(time.DateOnly) }
	today, tomorrow := date(day), date(day.AddDate(0, 0, 1))
	lastWeek, lastWeekEnd := date(monday.AddDate(0, 0, -7)), date(monday.AddDate(0, 0, -1))
	lastMonth := day.AddDate(0, 0, -day.Day()).Format("2006-01")

	var b strings.Builder
	b.WriteString(`You prepare a search over a person's documents. Say what the question tells about the TIME of the documents it asks for. Answer with one JSON object and nothing else:

{"query": "...", "from": "...", "to": "...", "order": "...", "ext": []}

Calendar:
`)
	fmt.Fprintf(&b, "today: %s (%s)\n", today, day.Weekday())
	fmt.Fprintf(&b, "yesterday: %s\n", date(day.AddDate(0, 0, -1)))
	fmt.Fprintf(&b, "tomorrow: %s\n", tomorrow)
	fmt.Fprintf(&b, "this week: %s to %s\n", date(monday), date(monday.AddDate(0, 0, 6)))
	fmt.Fprintf(&b, "last week: %s to %s\n", lastWeek, lastWeekEnd)
	fmt.Fprintf(&b, "next week: %s to %s\n", date(monday.AddDate(0, 0, 7)), date(monday.AddDate(0, 0, 13)))
	fmt.Fprintf(&b, "this month: %s\n", day.Format("2006-01"))
	fmt.Fprintf(&b, "last month: %s\n", lastMonth)
	fmt.Fprintf(&b, "this year: %d\nlast year: %d\n", day.Year(), day.Year()-1)
	b.WriteString(`
How to fill it, for a question in any language:
1. order: "newest" when the question asks for the latest, the last, the newest or the most recent document, message, invoice, meeting and so on. "oldest" when it asks for the first, the earliest or the oldest one. Else "".
2. from, to: when the question says when the documents are from (a year, a month, a day, or words such as today, yesterday, tomorrow, this week, last week, next week, this month, last month, this year, last year), from is the first and to the last date of that time. Take the dates of such words from the calendar. Write YYYY, YYYY-MM or YYYY-MM-DD. Else "".
3. A date or a word like "last" or "first" that is part of the subject, and does not say which document or when it is from, changes nothing.
4. query: the words to search for, in the language of the question, without the words used for 1 and 2 and without question words.
5. ext: ["eml","msg","mbox"] when the question asks for mails, ["ics"] for appointments and calendar entries, else [].

Examples:
`)
	example := func(question, query, from, to, order, ext string) {
		fmt.Fprintf(&b, "%s -> {\"query\": %q, \"from\": %q, \"to\": %q, \"order\": %q, \"ext\": [%s]}\n", question, query, from, to, order, ext)
	}
	example("en son gelen kira dekontu", "kira dekontu", "", "", OrderNewest, "")
	example("the first offer we sent to Acme", "offer Acme", "", "", OrderOldest, "")
	example("bugün gelen faturalar", "faturalar", today, today, "", "")
	example("geçen ayki servis raporu", "servis raporu", lastMonth, lastMonth, "", "")
	example("what was signed last week?", "signed", lastWeek, lastWeekEnd, "", "")
	example("what is on my calendar tomorrow?", "calendar", tomorrow, tomorrow, "", `"ics"`)
	example("payments made this year", "payments", fmt.Sprint(day.Year()), fmt.Sprint(day.Year()), "", "")
	example("kargo faturası Şubat 2023", "kargo faturası", "2023-02", "2023-02", "", "")
	example("the last mail from Maria about the roof", "Maria roof", "", "", OrderNewest, `"eml", "msg", "mbox"`)
	example("garanti süresi ne zaman bitiyor?", "garanti süresi ne zaman bitiyor", "", "", "", "")
	example("how is the first page of the report formatted?", "first page of the report formatted", "", "", "", "")
	if earlier = earlier[max(0, len(earlier)-planEarlier):]; len(earlier) > 0 {
		b.WriteString("\nEarlier questions of the conversation, for what this one refers to:\n")
		for _, q := range earlier {
			b.WriteString("- " + strings.Join(strings.Fields(q), " ") + "\n")
		}
	}
	b.WriteString("\nQuestion: " + question)
	return b.String()
}

// ParseSearchPlan reads the answer to PlanPrompt. An answer that is no plan, or has a
// date or an order that is none, is an error: the question is then searched as it is.
func ParseSearchPlan(answer string) (SearchPlan, error) {
	var p SearchPlan
	start, end := strings.IndexByte(answer, '{'), strings.LastIndexByte(answer, '}')
	if start < 0 || end < start {
		return p, fmt.Errorf("no plan in %q", answer)
	}
	if err := json.Unmarshal([]byte(answer[start:end+1]), &p); err != nil {
		return SearchPlan{}, fmt.Errorf("reading the plan: %w", err)
	}
	var err error
	if p.From, err = ParseDateBound(p.From); err != nil {
		return SearchPlan{}, err
	}
	if p.To, err = ParseDateBound(p.To); err != nil {
		return SearchPlan{}, err
	}
	if p.Order, err = ParseOrder(p.Order); err != nil {
		return SearchPlan{}, err
	}
	if p.From != "" && p.To != "" && p.From > p.To+"~" {
		return SearchPlan{}, fmt.Errorf("a time from %s to %s", p.From, p.To)
	}
	p.Query = strings.Join(strings.Fields(p.Query), " ")
	for i, e := range p.Ext {
		p.Ext[i] = "." + strings.ToLower(strings.TrimLeft(strings.TrimSpace(e), "."))
	}
	return p, nil
}

// Plan has the model read the SearchPlan of question.
func (e *LLMQueryExpander) Plan(ctx context.Context, question string, earlier []string, now time.Time) (SearchPlan, error) {
	prompt := PlanPrompt(question, earlier, now)
	out, err := e.complete(ctx, e.translate, "plan\x00"+prompt, prompt)
	if err != nil {
		return SearchPlan{}, err
	}
	return ParseSearchPlan(out)
}

// PlanSearch returns the plan of a question that is to be searched with opts, when
// these have a translator that also plans (WithQueryTranslator; LLMQueryExpander
// does). ok is false when the question is to be searched as it is: there is nobody
// to plan, the caller has set dates or an order, the model gave no plan, or the plan
// says nothing about dates. A planned question is searched once, with plan.Query and
// plan.Options after opts: the plan has read the earlier questions already.
func PlanSearch(ctx context.Context, question string, earlier []string, opts []SearchOption) (plan SearchPlan, ok bool) {
	var set SearchConfig
	for _, o := range opts {
		o(&set)
	}
	p, plans := set.Translator.(SearchPlanner)
	if !plans || set.byDate() || len(question) > planMaxQuestion || strings.TrimSpace(question) == "" {
		return plan, false
	}
	ctx, cancel := context.WithTimeout(ctx, planTimeout)
	defer cancel()
	plan, err := p.Plan(ctx, question, earlier, time.Now())
	if err != nil {
		fmt.Fprintf(warnings{}, "search plan warning: %v (searching the question as it is)\n", err)
		return SearchPlan{}, false
	}
	plan.asked = question
	return plan, plan.ByDate()
}
