package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
)

const (
	slotCount     = 2
	leaseDuration = 60 * time.Second
)

var (
	errSlotsBusy      = errors.New("Both execution slots are busy. Try again shortly.")
	errDraining       = errors.New("The judge is shutting down.")
	errInvalidGrading = errors.New("This problem's grading is broken.")
)

type jobQueue struct {
	store      *jobStore
	sandbox    *sandbox
	ctx        context.Context
	cancelWork context.CancelFunc
	wake       chan struct{}
	running    sync.WaitGroup

	mu       sync.Mutex
	draining bool
	slots    int
	active   map[string]context.CancelFunc
}

func newJobQueue(store *jobStore, sandbox *sandbox) *jobQueue {
	ctx, cancel := context.WithCancel(context.Background())
	return &jobQueue{
		store: store, sandbox: sandbox, ctx: ctx, cancelWork: cancel,
		wake: make(chan struct{}, 1), active: make(map[string]context.CancelFunc),
	}
}

func (q *jobQueue) start() {
	recovery := time.After(leaseDuration + time.Second)
	for {
		claimed, err := q.claimOne()
		if claimed {
			continue
		}
		var retry <-chan time.Time
		if err != nil {
			retry = time.After(5 * time.Second)
			recovery = time.After(leaseDuration + time.Second)
		}
		select {
		case <-q.ctx.Done():
			return
		case <-q.wake:
		case <-retry:
		case <-recovery:
		}
	}
}

func (q *jobQueue) claimOne() (bool, error) {
	if q.acquire() != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(q.ctx, 5*time.Second)
	job, err := q.store.claim(ctx)
	cancel()
	if err != nil || job == nil {
		q.release()
		return false, err
	}
	ctx, cancel = context.WithCancel(q.ctx)
	q.mu.Lock()
	q.active[job.id] = cancel
	q.mu.Unlock()
	go func() {
		q.work(ctx, job)
		cancel()
		q.mu.Lock()
		delete(q.active, job.id)
		q.mu.Unlock()
		q.release()
		q.notify()
	}()
	return true, nil
}

func (q *jobQueue) work(ctx context.Context, job *claimedJob) {
	state, failure, total := "failed", "", 0
	var result *RunResult
	switch {
	case job.state == "canceling":
		state = "canceled"
	case job.attempts > 2:
		failure = "Execution was interrupted twice. Submit again to retry."
	default:
		var err error
		result, total, err = q.grade(ctx, job.problemID, job.code, "submit")
		switch {
		case err == nil:
			state = "completed"
		case errors.Is(err, errInvalidGrading):
			failure = err.Error()
		case job.attempts < 2:
			state = "queued"
		default:
			failure = "The execution runtime was interrupted."
		}
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.store.finish(saveCtx, job, state, result, total, failure); err != nil && !errors.Is(err, errJobOwnership) {
		log.Print("Could not save a job's result; it retries when its lease expires.")
		time.AfterFunc(leaseDuration, q.notify)
	}
}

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
	cases := total
	if mode == "example" {
		cases = 1
	}
	result := &RunResult{}
	if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(output, result) != nil ||
		(result.GetError() == "" && len(result.Cases) != cases) {
		return nil, 0, errInvalidGrading
	}
	return result, total, nil
}

func (q *jobQueue) acquire() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.draining:
		return errDraining
	case q.slots >= slotCount:
		return errSlotsBusy
	}
	q.slots++
	q.running.Add(1)
	return nil
}

func (q *jobQueue) release() {
	q.mu.Lock()
	q.slots--
	q.mu.Unlock()
	q.running.Done()
}

func (q *jobQueue) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *jobQueue) drain(grace time.Duration) {
	q.mu.Lock()
	q.draining = true
	q.mu.Unlock()
	timer := time.AfterFunc(grace, q.cancelWork)
	q.running.Wait()
	timer.Stop()
	q.cancelWork()
}
