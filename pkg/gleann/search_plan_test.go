package gleann

import (
	"context"
	"errors"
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
