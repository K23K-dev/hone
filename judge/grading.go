package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
)

var errInvalidGrading = errors.New("This problem's grading is broken.")

func parseGrading(spec []byte) (string, int, error) {
	var parsed struct {
		Runtime string            `json:"runtime"`
		Cases   []json.RawMessage `json:"cases"`
	}
	if json.Unmarshal(spec, &parsed) != nil || len(parsed.Cases) == 0 {
		return "", 0, errInvalidGrading
	}
	image := graderImages[parsed.Runtime]
	if image == "" {
		return "", 0, errInvalidGrading
	}
	return image, len(parsed.Cases), nil
}

func (q *jobQueue) grade(ctx context.Context, problemID, code, mode string) (*RunResult, int, error) {
	spec, err := q.store.grading(ctx, problemID)
	if err != nil {
		return nil, 0, err
	}
	image, total, err := parseGrading(spec)
	if err != nil {
		return nil, 0, err
	}
	payload, _ := json.Marshal(map[string]any{
		"problemId": problemID, "spec": json.RawMessage(spec), "code": code, "mode": mode,
	})
	started := time.Now()
	output, err := q.sandbox.run(ctx, image, payload)
	if limit, ok := errors.AsType[limitError](err); ok {
		message := limit.Error()
		return &RunResult{Error: &message, DurationMs: float64(time.Since(started).Milliseconds())}, total, nil
	}
	if err != nil {
		return nil, 0, err
	}
	expectedCases := total
	if mode == "example" {
		expectedCases = 1
	}
	result := &RunResult{}
	decoder := protojson.UnmarshalOptions{DiscardUnknown: true}
	if err := decoder.Unmarshal(output, result); err != nil {
		return nil, 0, errInvalidGrading
	}
	if result.GetError() == "" && len(result.Cases) != expectedCases {
		return nil, 0, errInvalidGrading
	}
	return result, total, nil
}

func encodeAttempt(job *claimedJob, result *RunResult, total int) []byte {
	passed := 0
	hasError := result.GetError() != ""
	for _, test := range result.Cases {
		if test.GetPassed() {
			passed++
		}
		if test.GetError() != "" {
			hasError = true
		}
	}
	status := "failed"
	if hasError {
		status = "error"
	} else if total > 0 && passed == total {
		status = "accepted"
	}
	data, _ := json.Marshal(map[string]any{
		"id":     "judge:" + job.id,
		"at":     time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"code":   job.code,
		"passed": passed,
		"total":  total,
		"status": status,
	})
	return data
}
