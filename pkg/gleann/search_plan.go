package gleann

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
}

// ByDate reports whether the plan limits or orders the documents by date. A plan
// that does not leaves the search of the question as it is.
func (p SearchPlan) ByDate() bool { return p.From != "" || p.To != "" || p.Order != "" }

// Options are the options of the search that the plan asks for.
func (p SearchPlan) Options() []SearchOption {
	if !p.ByDate() {
		return nil
	}
	opts := []SearchOption{WithDates(p.From, p.To), WithOrder(p.Order)}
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
// model does not know what day it is, and small models count days badly.
func PlanPrompt(question string, earlier []string, now time.Time) string {
	var b strings.Builder
	b.WriteString(`You prepare a search over a person's documents. Read the question and say whether it limits the documents to a time, or asks for the newest or the oldest one. Answer with one JSON object and nothing else:

{"query": "...", "from": "...", "to": "...", "order": "...", "ext": []}

- query: the words to search for, in the language of the question, without the words about time and order and without question words. "" when nothing is left.
- from, to: the first and the last date of the time the question limits the documents to, as YYYY, YYYY-MM or YYYY-MM-DD. "" when the question names no time. A date that is only what the question is about, not when the document is from, stays in query.
- order: "newest" when the question asks for the latest, last or most recent one, "oldest" for the first or earliest one, else "".
- ext: the file types when the question asks for one kind of file: ["eml","msg","mbox"] for mails, ["ics"] for calendar entries and appointments, ["pdf"], ["docx"], ["xlsx"]. Else [].

Most questions have no time and no order: then from, to and order are "".

Calendar:
`)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	lastMonth := day.AddDate(0, 0, -day.Day())
	date := func(t time.Time) string { return t.Format(time.DateOnly) }
	fmt.Fprintf(&b, "today: %s (%s)\n", date(day), day.Weekday())
	fmt.Fprintf(&b, "yesterday: %s\n", date(day.AddDate(0, 0, -1)))
	fmt.Fprintf(&b, "tomorrow: %s\n", date(day.AddDate(0, 0, 1)))
	fmt.Fprintf(&b, "this week: %s to %s\n", date(monday), date(monday.AddDate(0, 0, 6)))
	fmt.Fprintf(&b, "last week: %s to %s\n", date(monday.AddDate(0, 0, -7)), date(monday.AddDate(0, 0, -1)))
	fmt.Fprintf(&b, "next week: %s to %s\n", date(monday.AddDate(0, 0, 7)), date(monday.AddDate(0, 0, 13)))
	fmt.Fprintf(&b, "this month: %s\n", day.Format("2006-01"))
	fmt.Fprintf(&b, "last month: %s\n", lastMonth.Format("2006-01"))
	fmt.Fprintf(&b, "this year: %d\nlast year: %d\n", day.Year(), day.Year()-1)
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
		fmt.Fprintf(os.Stderr, "search plan warning: %v (searching the question as it is)\n", err)
		return SearchPlan{}, false
	}
	return plan, plan.ByDate()
}
