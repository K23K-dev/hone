package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestDrain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		durations []time.Duration
		elapsed   time.Duration
	}{
		{"idle", nil, 0},
		{"early", []time.Duration{time.Second, 3 * time.Second}, 3 * time.Second},
		{"late", []time.Duration{time.Second, 8 * time.Second}, 6 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := newJobQueue(nil, nil)
				for _, d := range tc.durations {
					if err := q.acquire(); err != nil {
						t.Fatal(err)
					}
					go func() {
						defer q.release()
						select {
						case <-time.After(d):
						case <-q.ctx.Done():
							time.Sleep(time.Second)
						}
					}()
				}
				start := time.Now()
				q.drain(5 * time.Second)
				if got := time.Since(start); got != tc.elapsed {
					t.Fatalf("elapsed %v expected %v", got, tc.elapsed)
				}
				if q.ctx.Err() == nil || q.slots != 0 || q.acquire() != errDraining {
					t.Fatal("bad post-drain state")
				}
			})
		})
	}
}
