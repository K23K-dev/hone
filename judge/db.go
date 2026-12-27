package main

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"
)

type jobStore struct{ pool *pgxpool.Pool }

var (
	errProblemMissing = errors.New("This problem is no longer available. Refresh the page.")
	errJobNotFound    = errors.New("Job not found.")
	errJobLeaseLost   = errors.New("job lease is no longer owned")
)

type claimedJob struct {
	id, problemID, code, state, owner string
	attempts                          int
}

func scanJob(row pgx.Row) (*JobSnapshot, error) {
	job := &JobSnapshot{}
	var state string
	var result []byte
	err := row.Scan(&job.JobId, &state, &result, &job.Error)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errJobNotFound
	}
	if err != nil {
		return nil, err
	}
	job.State = JobState(JobState_value["JOB_STATE_"+strings.ToUpper(state)])
	if result != nil {
		job.Result = &RunResult{}
		if err := protojson.Unmarshal(result, job.Result); err != nil {
			return nil, err
		}
	}
	return job, nil
}

func (s *jobStore) grading(ctx context.Context, problemID string) ([]byte, error) {
	var grading []byte
	err := s.pool.QueryRow(ctx, `SELECT grading FROM problems WHERE id = $1`, problemID).Scan(&grading)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errProblemMissing
	}
	return grading, err
}

func (s *jobStore) submissionGrading(ctx context.Context, job *claimedJob) (string, []byte, error) {
	var state string
	var grading []byte
	err := s.pool.QueryRow(ctx, `
		SELECT j.state, p.grading
		FROM jobs AS j
		JOIN problems AS p ON p.id = j.problem_id
		WHERE j.id = $1 AND j.owner_token = $2`, job.id, job.owner).Scan(&state, &grading)
	return state, grading, err
}

func (s *jobStore) find(ctx context.Context, id string) (*JobSnapshot, error) {
	return scanJob(s.pool.QueryRow(ctx, `SELECT id, state, result, error FROM jobs WHERE id = $1`, id))
}

func (s *jobStore) submit(ctx context.Context, id, problemID, code string) (*JobSnapshot, error) {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO jobs (id, problem_id, code)
		SELECT $1, id, $3 FROM problems WHERE id = $2
		ON CONFLICT (id) DO NOTHING`, id, problemID, code)
	if err != nil {
		return nil, err
	}
	job, err := s.find(ctx, id)
	if errors.Is(err, errJobNotFound) {
		return nil, errProblemMissing
	}
	return job, err
}

func (s *jobStore) claim(ctx context.Context) (*claimedJob, error) {
	job := &claimedJob{}
	err := s.pool.QueryRow(ctx, `
		UPDATE jobs
		SET state = CASE WHEN state = 'queued' THEN 'running' ELSE state END,
		    owner_token = gen_random_uuid(),
		    lease_until = now() + interval '60 seconds',
		    attempts = attempts + 1
		WHERE id = (
			SELECT id FROM jobs
			WHERE state = 'queued' OR (state IN ('running', 'canceling') AND lease_until < now())
			ORDER BY created_at
			LIMIT 1
			FOR UPDATE SKIP LOCKED)
		RETURNING id, problem_id, code, state, owner_token, attempts`).
		Scan(&job.id, &job.problemID, &job.code, &job.state, &job.owner, &job.attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return job, nil
}

func (s *jobStore) finish(ctx context.Context, job *claimedJob, outcome jobOutcome) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var current string
		err := tx.QueryRow(ctx, `SELECT state FROM jobs WHERE id = $1 AND owner_token = $2 FOR UPDATE`,
			job.id, job.owner).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return errJobLeaseLost
		}
		if err != nil {
			return err
		}
		if current == "canceling" {
			outcome = jobOutcome{state: "canceled"}
		}
		var encoded []byte
		if outcome.result != nil {
			if encoded, err = protojson.Marshal(outcome.result); err != nil {
				return err
			}
		}

		_, err = tx.Exec(ctx, `
			UPDATE jobs
			SET state = $2,
			    result = $3,
			    error = NULLIF($4, ''),
			    owner_token = NULL,
			    lease_until = NULL
			WHERE id = $1`,
			job.id, outcome.state, encoded, outcome.failure,
		)

		if err != nil {
			return err
		}
		if outcome.state != "completed" {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO submissions (id, problem_id, attempt) VALUES ($1, $2, $3)`,
			"judge:"+job.id, job.problemID, encodeAttempt(job, outcome.result, outcome.total))
		return err
	})
}

func (s *jobStore) cancel(ctx context.Context, id string) (*JobSnapshot, error) {
	return scanJob(s.pool.QueryRow(ctx, `
		UPDATE jobs
		SET state = CASE state
			WHEN 'queued' THEN 'canceled'
			WHEN 'running' THEN 'canceling'
			ELSE state
		END
		WHERE id = $1
		RETURNING id, state, result, error`, id))
}
