package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

const (
	slotCount     = 2
	leaseDuration = 60 * time.Second
)

var (
	errSlotsBusy = errors.New("Both execution slots are busy. Try again shortly.")
	errDraining  = errors.New("The judge is shutting down.")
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
		claimed, err := q.claimAndStart()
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

func (q *jobQueue) claimAndStart() (bool, error) {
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
		q.processJob(ctx, job)
		cancel()
		q.mu.Lock()
		delete(q.active, job.id)
		q.mu.Unlock()
		q.release()
		q.notify()
	}()
	return true, nil
}

type jobOutcome struct {
	state   string
	result  *RunResult
	total   int
	failure string
}

func (q *jobQueue) executeJob(ctx context.Context, job *claimedJob) jobOutcome {
	if job.state == "canceling" {
		return jobOutcome{state: "canceled"}
	}
	if job.attempts > 2 {
		return jobOutcome{state: "failed", failure: "Execution was interrupted twice. Submit again to retry."}
	}

	result, total, err := q.grade(ctx, job.problemID, job.code, "submit")
	switch {
	case err == nil:
		return jobOutcome{state: "completed", result: result, total: total}
	case errors.Is(err, errInvalidGrading):
		return jobOutcome{state: "failed", failure: err.Error()}
	case job.attempts < 2:
		return jobOutcome{state: "queued"}
	default:
		return jobOutcome{state: "failed", failure: "The execution runtime was interrupted."}
	}
}

func (q *jobQueue) processJob(ctx context.Context, job *claimedJob) {
	outcome := q.executeJob(ctx, job)
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := q.store.finish(saveCtx, job, outcome); err != nil && !errors.Is(err, errJobOwnership) {
		log.Print("Could not save a job's result; it retries when its lease expires.")
		time.AfterFunc(leaseDuration, q.notify)
	}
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
