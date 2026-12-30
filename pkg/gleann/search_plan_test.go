package gleann

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseSearchPlan(t *testing.T) {
	for answer, want := range map[string]SearchPlan{
		`{"query": "internet faturası", "from": "", "to": "", "order": "newest", "ext": []}`:            {Query: "internet faturası", Order: OrderNewest, Ext: []string{}},
		"```json\n{\"query\":\"toplantı\",\"from\":\"2026-11\",\"to\":\"2026-11\",\"order\":\"\"}\n```": {Query: "toplantı", From: "2026-11", To: "2026-11"},
		`Here it is: {"query":" Ahmet ","order":"Newest","ext":["EML",".msg"," mbox"]} done`:            {Query: "Ahmet", Order: OrderNewest, Ext: []string{".eml", ".msg", ".mbox"}},
		`{"query":"kira sözleşmesi depozito","from":"","to":"","order":""}`:                             {Query: "kira sözleşmesi depozito"},
	} {
		got, err := ParseSearchPlan(answer)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v, want %+v", answer, got, err, want)
		}
	}
	for _, bad := range []string{
		"I cannot tell.", `{"query": 3}`, `{"from":"last month"}`, `{"order":"latest"}`, `{"from":"2026-12","to":"2026-11"}`, `{"to":"15.12.2026"}`,
	} {
		if p, err := ParseSearchPlan(bad); err == nil {
			t.Errorf("%s is read as the plan %+v", bad, p)
		}
	}
	if (SearchPlan{Query: "x", Ext: []string{".pdf"}}).ByDate() || (SearchPlan{Query: "x", Ext: []string{".pdf"}}).Options() != nil {
		t.Error("a plan without dates changes the search")
	}
	var c SearchConfig
	for _, o := range (SearchPlan{From: "2026", Order: OrderOldest, Ext: []string{".eml"}}).Options() {
		o(&c)
	}
	if c.DateFrom != "2026" || c.Order != OrderOldest || len(c.MetadataFilters) != 1 || c.MetadataFilters[0].Field != "ext" {
		t.Errorf("the options of a plan give %+v", c)
	}
}

func TestPlanPromptHasTheCalendar(t *testing.T) {
	p := PlanPrompt("geçen hafta gelen e-postalar", []string{"old", "en son internet faturam ne kadar?", "peki  ondan\nönceki?"}, time.Date(2026, 12, 29, 23, 30, 0, 0, time.UTC))
	for _, want := range []string{
		"today: 2026-12-29 (Tuesday)\n", "yesterday: 2026-12-28\n", "tomorrow: 2026-12-30\n",
		"this week: 2026-12-28 to 2027-01-03\n", "last week: 2026-12-21 to 2026-12-27\n", "next week: 2027-01-04 to 2027-01-10\n",
		"this month: 2026-12\n", "last month: 2026-11\n", "this year: 2026\nlast year: 2025\n",
		"- en son internet faturam ne kadar?\n- peki ondan önceki?\n", "\nQuestion: geçen hafta gelen e-postalar",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "- old\n") {
		t.Error("the prompt has more earlier questions than it should")
	}
	// The examples carry the dates of that day, not fixed ones.
	for _, want := range []string{
		`bugün gelen faturalar -> {"query": "faturalar", "from": "2026-12-29", "to": "2026-12-29", "order": "", "ext": []}`,
		`geçen ayki servis raporu -> {"query": "servis raporu", "from": "2026-11", "to": "2026-11", "order": "", "ext": []}`,
		`what was signed last week? -> {"query": "signed", "from": "2026-12-21", "to": "2026-12-27", "order": "", "ext": []}`,
		`payments made this year -> {"query": "payments", "from": "2026", "to": "2026", "order": "", "ext": []}`,
		`the last mail from Maria about the roof -> {"query": "Maria roof", "from": "", "to": "", "order": "newest", "ext": ["eml", "msg", "mbox"]}`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks the example %q:\n%s", want, p)
		}
	}
	// Every example is a plan that the parser reads.
	for _, line := range strings.Split(p, "\n") {
		if _, plan, ok := strings.Cut(line, " -> "); ok {
			if _, err := ParseSearchPlan(plan); err != nil {
				t.Errorf("the example %q is no plan: %v", line, err)
			}
		}
	}
	// The first of March: last month is February, and a Sunday ends its week.
	p = PlanPrompt("q", nil, time.Date(2026, 3, 1, 0, 10, 0, 0, time.UTC))
	for _, want := range []string{"today: 2026-03-01 (Sunday)", "this week: 2026-02-23 to 2026-03-01", "last month: 2026-02\n"} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt of 1 March lacks %q", want)
		}
	}
	if strings.Contains(p, "Earlier questions") {
		t.Error("earlier questions without any")
	}
}

// planner answers every question with one plan.
type planner struct {
	translator
	plan    SearchPlan
	err     error
	asked   []string
	earlier [][]string
}

func (p *planner) Plan(_ context.Context, question string, earlier []string, _ time.Time) (SearchPlan, error) {
	p.asked, p.earlier = append(p.asked, question), append(p.earlier, earlier)
	return p.plan, p.err
}

func TestPlanSearch(t *testing.T) {
	ctx := context.Background()
	p := &planner{plan: SearchPlan{Query: "internet faturası", Order: OrderNewest}}
	with := []SearchOption{WithTopK(3), WithQueryTranslator(p)}
	plan, ok := PlanSearch(ctx, "en son internet faturam ne kadar?", []string{"earlier"}, with)
	if !ok || plan.Query != "internet faturası" || len(p.asked) != 1 || !reflect.DeepEqual(p.earlier[0], []string{"earlier"}) {
		t.Fatalf("plan %+v, %v, asked %v", plan, ok, p.asked)
	}
	for name, opts := range map[string][]SearchOption{
		"nobody to plan":      {WithTopK(3)},
		"dates of the caller": append(with[:2:2], WithDates("2026", "")),
		"order of the caller": append(with[:2:2], WithOrder(OrderOldest)),
	} {
		if _, ok := PlanSearch(ctx, "en son internet faturam", nil, opts); ok || len(p.asked) != 1 {
			t.Errorf("%s: planned all the same", name)
		}
	}
	if _, ok := PlanSearch(ctx, strings.Repeat("uzun ", 400), nil, with); ok || len(p.asked) != 1 {
		t.Error("a pasted text is planned")
	}
	p.plan = SearchPlan{Query: "depozito"}
	if _, ok := PlanSearch(ctx, "depozito ne kadar?", nil, with); ok {
		t.Error("a plan without dates changes the search")
	}
	p.err = errors.New("model is down")
	if _, ok := PlanSearch(ctx, "en son fatura", nil, with); ok {
		t.Error("a plan although the model failed")
	}
}

// recordingSearcher remembers what it was asked for.
type recordingSearcher struct {
	queries []string
	configs []SearchConfig
}

func (r *recordingSearcher) Search(_ context.Context, query string, opts ...SearchOption) ([]SearchResult, error) {
	var c SearchConfig
	for _, o := range opts {
		o(&c)
	}
	r.queries, r.configs = append(r.queries, query), append(r.configs, c)
	return []SearchResult{{ID: int64(len(r.queries)), Text: query}}, nil
}

func (r *recordingSearcher) Close() error { return nil }

// TestChatSearchesByItsPlan: a question about a time is searched once, with the words
// and the dates of its plan; other questions as before, with the earlier ones.
func TestChatSearchesByItsPlan(t *testing.T) {
	ctx := context.Background()
	rec := &recordingSearcher{}
	c := NewChat(rec, DefaultChatConfig())
	p := &planner{plan: SearchPlan{Query: "internet faturası", Order: OrderNewest, From: "2026"}}
	c.history = []ChatMessage{{Role: "user", Content: "kira ne kadar?"}, {Role: "assistant", Content: "5000 TL"}}
	if _, err := c.searchFresh(ctx, "en son internet faturam?", WithQueryTranslator(p), WithTopK(4)); err != nil {
		t.Fatal(err)
	}
	if len(rec.queries) != 1 || rec.queries[0] != "internet faturası" || rec.configs[0].Order != OrderNewest || rec.configs[0].DateFrom != "2026" || rec.configs[0].TopK != 4 {
		t.Errorf("searched %q with %+v", rec.queries, rec.configs)
	}
	if len(p.earlier) != 1 || !reflect.DeepEqual(p.earlier[0], []string{"kira ne kadar?"}) {
		t.Errorf("the plan saw the earlier questions %v", p.earlier)
	}
	rec.queries, rec.configs, p.plan = nil, nil, SearchPlan{Query: "depozito"}
	if _, err := c.searchFresh(ctx, "peki depozito?", WithQueryTranslator(p)); err != nil {
		t.Fatal(err)
	}
	if len(rec.queries) != 2 || rec.queries[0] != "peki depozito?" || rec.configs[0].Order != "" {
		t.Errorf("a question without a time is searched as %q with %+v", rec.queries, rec.configs)
	}
}

// TestSearchByPlan: when the search by a plan finds nothing, or the index has no
// dates, the question is searched as typed and a note says so; a plan that only
// orders has nothing to fall back to.
func TestSearchByPlan(t *testing.T) {
	hit := []SearchResult{{ID: 1, Text: "typed"}}
	typed := func() ([]SearchResult, error) { return hit, nil }
	none := func() ([]SearchResult, error) { return nil, nil }
	month := SearchPlan{Query: "toplantı", From: "2026-11", To: "2026-11", Ext: []string{".ics"}}
	for _, c := range []struct {
		name    string
		plan    SearchPlan
		planned func() ([]SearchResult, error)
		typed   func() ([]SearchResult, error)
		want    string // the text of the first result, "" for none
		note    string // what the note holds, "" for no note
		err     bool
	}{
		{"the plan answers", month, func() ([]SearchResult, error) { return []SearchResult{{Text: "planned"}}, nil }, typed, "planned", "only from documents dated from 2026-11 to 2026-11, files .ics.", false},
		{"the plan orders", SearchPlan{Query: "fatura", Order: OrderOldest}, func() ([]SearchResult, error) { return []SearchResult{{Text: "planned"}}, nil }, typed, "planned", "the oldest first: [1] is from the oldest document", false},
		{"nothing in that time", month, none, typed, "typed", "dated from 2026-11 to 2026-11, files .ics", false},
		{"from a day on", SearchPlan{From: "2026-11-03"}, none, typed, "typed", "dated from 2026-11-03 on", false},
		{"nothing at all", month, none, none, "", "", false},
		{"only an order", SearchPlan{Query: "fatura", Order: OrderNewest}, none, typed, "", "", false},
		{"an index without dates", SearchPlan{Query: "fatura", Order: OrderNewest}, func() ([]SearchResult, error) { return nil, fmt.Errorf("index x: %w", ErrNoDates) }, typed, "typed", "does not know the dates", false},
		{"the search fails", month, func() ([]SearchResult, error) { return nil, errors.New("broken") }, typed, "", "", true},
		{"the typed search fails", month, none, func() ([]SearchResult, error) { return nil, errors.New("broken") }, "", "", true},
	} {
		results, note, err := SearchByPlan(c.plan, c.planned, c.typed)
		got := ""
		if len(results) > 0 {
			got = results[0].Text
		}
		if got != c.want || (err != nil) != c.err || (c.note == "") != (note == "") || !strings.Contains(note, c.note) {
			t.Errorf("%s: results %q, note %q, error %v", c.name, got, note, err)
		}
	}
}

// emptyByDate finds nothing for a search with dates and one passage without.
type emptyByDate struct{ recordingSearcher }

func (e *emptyByDate) Search(ctx context.Context, query string, opts ...SearchOption) ([]SearchResult, error) {
	results, err := e.recordingSearcher.Search(ctx, query, opts...)
	if c := e.configs[len(e.configs)-1]; c.byDate() {
		return nil, err
	}
	results[0].Metadata = map[string]any{"source": "tutanak.md", "kind": "docs", MetaDate: "2026-08-14"}
	return results, err
}

// TestChatTellsTheModelWhenThePlanFoundNothing: the passages of the typed question
// follow a note, with their dates, and the next question starts without it.
func TestChatTellsTheModelWhenThePlanFoundNothing(t *testing.T) {
	ctx := context.Background()
	rec := &emptyByDate{}
	c := NewChat(rec, DefaultChatConfig())
	p := &planner{plan: SearchPlan{Query: "toplantı", From: "2026-11", To: "2026-11"}}
	results, err := c.searchFresh(ctx, "geçen ay hangi toplantılar yapıldı?", WithQueryTranslator(p))
	if err != nil || len(results) != 1 || len(rec.queries) != 2 || rec.queries[0] != "toplantı" || rec.queries[1] != "geçen ay hangi toplantılar yapıldı?" {
		t.Fatalf("results %v, %v, searched %q", results, err, rec.queries)
	}
	first := c.formatResult(results[0], 1)
	if !strings.HasPrefix(first, "Note: nothing was found with the limits that the question seems to set (dated from 2026-11 to 2026-11).") ||
		!strings.Contains(first, "(source: tutanak.md, dated 2026-08-14)") {
		t.Errorf("the first passage of the context: %q", first)
	}
	if second := c.formatResult(results[0], 2); strings.Contains(second, "Note:") {
		t.Errorf("the note is in front of every passage: %q", second)
	}
	p.plan = SearchPlan{Query: "depozito"}
	results, err = c.searchFresh(ctx, "depozito ne kadar?", WithQueryTranslator(p))
	if err != nil || len(results) != 1 || strings.Contains(c.formatResult(results[0], 1), "Note:") {
		t.Errorf("the note of the question before is still there: %v, %v", results, err)
	}
}
