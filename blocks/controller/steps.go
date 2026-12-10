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
	if r.waits() {
		return
	}
	if r.wait == 0 {
		r.wait = shortestWaitBeforeRetrying
	} else {
		r.wait = min(2*r.wait, longestWaitBeforeRetrying)
	}
	r.at = time.Now().Add(r.wait)
}

type failureWait struct {
	retry   retryWait
	failure error
}

func (f *failureWait) waits() bool {
	return f.retry.waits()
}

func (f *failureWait) noteFailure(err error) {
	f.retry.lengthen()
	f.failure = err
}

func (f *failureWait) resetBackoff() {
	f.retry = retryWait{}
}

func (f *failureWait) noteSuccess() {
	*f = failureWait{}
}

type step struct {
	failureWait
	inFlight bool
}

func (s *step) mayStart() bool {
	return !s.inFlight && !s.waits()
}

func (s *step) begin() {
	s.inFlight = true
}

func (s *step) succeeded() {
	*s = step{}
}

func (s *step) abandon() {
	s.inFlight = false
}

func (s *step) failed(err error) {
	s.inFlight = false
	s.noteFailure(err)
}
