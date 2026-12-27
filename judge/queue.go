package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

const (
	slotCount            = 2
	maxExecutionAttempts = 2
	leaseDuration        = 60 * time.Second
)

var (
	errSlotsBusy = errors.New("Both execution slots are busy. Try again shortly.")
	errDraining  = errors.New("The judge is shutting down.")
)

type activeAttempt struct{ cancel context.CancelFunc }

type jobQueue struct {
	store      *jobStore
	sandbox    *sandbox
	ctx        context.Context
	cancelWork context.CancelFunc
	wake       chan struct{}
	running    sync.WaitGroup

	mu            sync.Mutex
	draining      bool
	slots         int
	cancelByJobID map[string]*activeAttempt
}

func newJobQueue(store *jobStore, sandbox *sandbox) *jobQueue {
	ctx, cancel := context.WithCancel(context.Background())
	return &jobQueue{
		store:         store,
		sandbox:       sandbox,
		ctx:           ctx,
		cancelWork:    cancel,
		wake:          make(chan struct{}, 1),
		cancelByJobID: make(map[string]*activeAttempt),
	}
}

func (q *jobQueue) start() {
	leaseRecheck := time.After(leaseDuration + time.Second)

	for {
		claimed, err := q.claimAndStart()
		if claimed {
			continue
		}

		var claimRetry <-chan time.Time

		if err != nil {
			claimRetry = time.After(5 * time.Second)
			leaseRecheck = time.After(leaseDuration + time.Second)
		}

		select {
		case <-q.ctx.Done():
			return
		case <-q.wake:
		case <-claimRetry:
		case <-leaseRecheck:
		}
	}
}

func (q *jobQueue) claimAndStart() (bool, error) {
	if q.acquire() != nil {
		return false, nil
	}
	claimCtx, cancelClaim := context.WithTimeout(q.ctx, 5*time.Second)
	job, err := q.store.claim(claimCtx)
	cancelClaim()

	if err != nil || job == nil {
		q.release()
		return false, err
	}

	jobCtx, cancelJob := context.WithCancel(q.ctx)
	attempt := &activeAttempt{cancel: cancelJob}

	q.mu.Lock()
	q.cancelByJobID[job.id] = attempt
	q.mu.Unlock()

	go func() {
		q.processJob(jobCtx, job)
		cancelJob()

		q.mu.Lock()
		if q.cancelByJobID[job.id] == attempt {
			delete(q.cancelByJobID, job.id)
		}
		q.mu.Unlock()

		q.releaseAndNotify()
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
	if job.attempts > maxExecutionAttempts {
		return jobOutcome{
			state:   "failed",
			failure: "Execution was interrupted twice. Submit again to retry.",
		}
	}

	state, spec, err := q.store.submissionGrading(ctx, job)
	if err != nil {
		return interruptedJob(job)
	}
	if state == "canceling" {
		return jobOutcome{state: "canceled"}
	}

	result, total, err := q.grade(ctx, job.problemID, job.code, "submit", spec)
	switch {
	case err == nil:
		return jobOutcome{state: "completed", result: result, total: total}
	case errors.Is(err, errInvalidGrading):
		return jobOutcome{state: "failed", failure: err.Error()}
	default:
		return interruptedJob(job)
	}
}

func interruptedJob(job *claimedJob) jobOutcome {
	if job.attempts < maxExecutionAttempts {
		return jobOutcome{state: "queued"}
	}
	return jobOutcome{state: "failed", failure: "The execution runtime was interrupted."}
}

func (q *jobQueue) processJob(ctx context.Context, job *claimedJob) {
	outcome := q.executeJob(ctx, job)
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := q.store.finish(saveCtx, job, outcome)
	if err == nil || errors.Is(err, errJobLeaseLost) {
		return
	}

	log.Print("Could not save a job's result; it retries when its lease expires.")
	time.AfterFunc(leaseDuration, q.notify)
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

func (q *jobQueue) releaseAndNotify() {
	q.release()
	q.notify()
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
