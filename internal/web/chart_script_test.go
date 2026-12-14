package web

import (
	"strings"
	"testing"
)

// The arithmetic of the item page's charts is in item-charts.js. This test runs
// it under node.

func TestTheChartsArithmetic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		job  cartJob
		want string
	}{
		{"round ticks cover the values", cartJob{"niceTicks", []any{0, 18, 4, 1}}, `[0,5,10,15,20]`},
		{"ticks reach below zero", cartJob{"niceTicks", []any{-7, 12, 4, 1}}, `[-10,-5,0,5,10,15]`},
		{"a count has no half steps", cartJob{"niceTicks", []any{0, 2, 4, 1}}, `[0,1,2]`},
		{"money steps stop at the minor unit", cartJob{"niceTicks", []any{0, 0.03, 4, 0.01}}, `[0,0.01,0.02,0.03]`},
		{"a single level of zero still has an axis", cartJob{"niceTicks", []any{0, 0, 4, 1}}, `[0,1]`},
		{"amounts hold zero", cartJob{"extent", []any{[]any{4, nil, 9}, true}}, `[0,9]`},
		{"negative amounts hold zero", cartJob{"extent", []any{[]any{-4, -9}, true}}, `[-9,0]`},
		{"prices need not hold zero", cartJob{"extent", []any{[]any{6, nil, 8}, false}}, `[6,8]`},
		{"a single price is given room", cartJob{"extent", []any{[]any{5, 5}, false}}, `[4.5,5.5]`},
		{"the nearer time", cartJob{"nearest", []any{[]any{10, 20, 40}, 31}}, `2`},
		{"of two as near, the earlier", cartJob{"nearest", []any{[]any{10, 20}, 15}}, `0`},
		{"before the first time", cartJob{"nearest", []any{[]any{10, 20}, -5}}, `0`},
		{"no times", cartJob{"nearest", []any{[]any{}, 5}}, `-1`},
		{"money is grouped as the server's", cartJob{"tickText", []any{1234567.5, 2, true}}, `"1,234,567.50"`},
		{"negative money", cartJob{"tickText", []any{-1000, 0, true}}, `"-1,000"`},
		{"money under a thousand", cartJob{"tickText", []any{0.001, 3, true}}, `"0.001"`},
		{"a quantity is not grouped", cartJob{"tickText", []any{12000, 0, false}}, `"12000"`},
		{"points ten pixels apart have room", cartJob{"isCrowded", []any{100, 11}}, `false`},
		{"points any closer crowd", cartJob{"isCrowded", []any{100, 12}}, `true`},
		{"a lone point has room", cartJob{"isCrowded", []any{0, 1}}, `false`},
		{"the day and the hour within two days", cartJob{"dateParts", []any{3600000, true}}, `{"day":"numeric","month":"short","hour":"2-digit","minute":"2-digit","hourCycle":"h23"}`},
		{"days within a year", cartJob{"dateParts", []any{30 * 86400000, true}}, `{"day":"numeric","month":"short"}`},
		{"days across two years", cartJob{"dateParts", []any{379 * 86400000, false}}, `{"day":"numeric","month":"short","year":"numeric"}`},
		{"a night into a new year", cartJob{"dateParts", []any{3600000, false}}, `{"day":"numeric","month":"short","year":"numeric"}`},
		{"months beyond 400 days", cartJob{"dateParts", []any{500 * 86400000, false}}, `{"month":"short","year":"numeric"}`},
		{"a level holds until the next, and to the end", cartJob{"levelPoints", []any{[]any{0, 10, 30}, []any{5, 2, 6}, 100}}, `[{"x":0,"y":5},{"x":10,"y":5},{"x":10,"y":2},{"x":30,"y":2},{"x":30,"y":6},{"x":100,"y":6}]`},
		{"a level holds up to a gap", cartJob{"levelPoints", []any{[]any{0, 10, 20}, []any{5, nil, 4}, 100}}, `[{"x":0,"y":5},{"x":10,"y":5},{"x":10,"y":null},{"x":20,"y":null},{"x":20,"y":4},{"x":100,"y":4}]`},
		{"a last gap runs nowhere", cartJob{"levelPoints", []any{[]any{0, 10}, []any{5, nil}, 100}}, `[{"x":0,"y":5},{"x":10,"y":5},{"x":10,"y":null},{"x":100,"y":null}]`},
		{"no times, no level", cartJob{"levelPoints", []any{[]any{}, []any{}, 100}}, `[]`},
	}
	jobs := make([]cartJob, len(tests))
	for i, tt := range tests {
		jobs[i] = tt.job
	}
	for i, raw := range runScript(t, "item-charts.js", jobs) {
		if got := strings.TrimSpace(string(raw)); got != tests[i].want {
			t.Errorf("%s: %s%v = %s, want %s", tests[i].name, tests[i].job.Fn, tests[i].job.Args, got, tests[i].want)
		}
	}
}
