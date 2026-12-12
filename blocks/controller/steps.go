package main

import (
	"errors"
	"sync/atomic"
	"time"
)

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

type ongoingFailure struct {
	failure      error
	failingSince time.Time
}

func (o *ongoingFailure) noteFailureSince(err error, since time.Time) {
	o.failure = err
	if o.failingSince.IsZero() {
		o.failingSince = since
	}
}

func (o *ongoingFailure) forget() {
	*o = ongoingFailure{}
}

func (o *ongoingFailure) problem() (failure error, since time.Time) {
	return o.failure, o.failingSince
}

type failureWait struct {
	retry retryWait
	ongoingFailure
}

func (f *failureWait) waits() bool {
	return f.retry.waits()
}

func (f *failureWait) noteFailure(err error) {
	f.noteFailureSince(err, time.Now())
}

func (f *failureWait) noteFailureSince(err error, since time.Time) {
	f.retry.lengthen()
	f.ongoingFailure.noteFailureSince(err, since)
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
	attempt  *progress
}

var errStepMadeNoProgress = errors.New("has made no progress")

func (s *step) mayStart() bool {
	return !s.inFlight && !s.waits()
}

func (s *step) begin() *progress {
	s.inFlight = true
	s.attempt = newProgress()
	return s.attempt
}

func (s *step) succeeded() {
	*s = step{}
}

func (s *step) abandon() {
	s.inFlight = false
}

func (s *step) problem() (failure error, since time.Time) {
	switch {
	case s.failure != nil:
		return s.failure, s.failingSince
	case s.inFlight:
		return errStepMadeNoProgress, s.attempt.last()
	}
	return nil, time.Time{}
}

func (s *step) failed(err error) {
	s.inFlight = false
	since := time.Now()
	if s.attempt != nil {
		since = s.attempt.last()
	}
	s.noteFailureSince(err, since)
}

type progress struct {
	lastAt atomic.Pointer[time.Time]
}

func newProgress() *progress {
	p := &progress{}
	p.made()
	return p
}

func (p *progress) made() {
	now := time.Now()
	p.lastAt.Store(&now)
}

func (p *progress) last() time.Time {
	return *p.lastAt.Load()
}
