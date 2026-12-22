package gleann

import (
	"encoding/json"
	"testing"
)

// An omitted weight is 1; an explicit 0 stays 0, also through a round trip.
func TestMemoryGraphEdgeWeightDefault(t *testing.T) {
	for in, want := range map[string]float64{
		`{"from":"a","to":"b"}`:               1,
		`{"from":"a","to":"b","weight":null}`: 1,
		`{"from":"a","to":"b","weight":0}`:    0,
		`{"from":"a","to":"b","weight":0.5}`:  0.5,
	} {
		e := MemoryGraphEdge{From: "stale"}
		if err := json.Unmarshal([]byte(in), &e); err != nil {
			t.Fatal(err)
		}
		if e.From != "a" || e.Weight != want {
			t.Errorf("%s: %+v, want weight %v", in, e, want)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var back MemoryGraphEdge
		if err := json.Unmarshal(b, &back); err != nil || back.Weight != want {
			t.Errorf("round trip of %s: %+v, %v", b, back, err)
		}
	}
}
