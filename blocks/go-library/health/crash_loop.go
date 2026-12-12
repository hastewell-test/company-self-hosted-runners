package health

import "time"

const TimeBetweenCrashesOfALoop = 10 * time.Minute

type CrashHistory struct {
	LastCrash    time.Time
	LoopingSince time.Time
}

func (h *CrashHistory) NoteCrash(at time.Time) {
	switch {
	case h.LastCrash.IsZero() || at.Sub(h.LastCrash) >= TimeBetweenCrashesOfALoop:
		h.LoopingSince = time.Time{}
	case h.LoopingSince.IsZero():
		h.LoopingSince = at
	}
	h.LastCrash = later(at, h.LastCrash)
}

func (h CrashHistory) LoopsAt(now time.Time) (since time.Time, loops bool) {
	if h.LoopingSince.IsZero() || now.Sub(h.LastCrash) >= TimeBetweenCrashesOfALoop {
		return time.Time{}, false
	}
	return h.LoopingSince, true
}
