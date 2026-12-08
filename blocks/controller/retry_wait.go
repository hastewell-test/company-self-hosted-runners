package main

import "time"

type retryWait struct {
	at   time.Time
	wait time.Duration
}

func (r *retryWait) waits() bool {
	return time.Now().Before(r.at)
}

func (r *retryWait) lengthen() {
	if r.wait == 0 {
		r.wait = shortestWaitBeforeRetrying
	} else {
		r.wait = min(2*r.wait, longestWaitBeforeRetrying)
	}
	r.at = time.Now().Add(r.wait)
}
