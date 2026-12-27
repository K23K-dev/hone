package main

import (
	"encoding/json"
	"testing"
)

func TestParseGrading(t *testing.T) {
	for _, spec := range []string{
		`{`, `{"runtime":"python"}`, `{"runtime":"python","cases":null}`,
		`{"runtime":"python","cases":[]}`, `{"runtime":"unknown","cases":[{}]}`,
	} {
		if _, _, err := parseGrading([]byte(spec)); err != errInvalidGrading {
			t.Errorf("parseGrading(%s): got %v, want invalid grading", spec, err)
		}
	}
	image, total, err := parseGrading([]byte(`{"runtime":"python","cases":[{},{}]}`))
	if err != nil || image != graderImages["python"] || total != 2 {
		t.Fatalf("got image %q, total %d, err %v", image, total, err)
	}
}

func TestAttemptStatus(t *testing.T) {
	ok, failure := true, "Runtime error"
	for _, test := range []struct {
		want  string
		total int
		cases []*CaseResult
	}{
		{"failed", 0, nil},
		{"failed", 1, []*CaseResult{{}}},
		{"error", 1, []*CaseResult{{Error: &failure}}},
		{"accepted", 1, []*CaseResult{{Passed: &ok}}},
	} {
		var saved struct{ Status string }
		data := encodeAttempt(&claimedJob{}, &RunResult{Cases: test.cases}, test.total)
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Status != test.want {
			t.Errorf("%d tests: got %q, want %q", test.total, saved.Status, test.want)
		}
	}
}
