package retrywait

import "time"

type Growing struct {
	first   time.Duration
	longest time.Duration
	wait    time.Duration
	dueAt   time.Time
}

func NewGrowing(first, longest time.Duration) *Growing {
	return &Growing{first: first, longest: longest}
}

func (g *Growing) Grow(now time.Time) {
	g.wait = min(max(2*g.wait, g.first), g.longest)
	g.dueAt = now.Add(g.wait)
}

func (g *Growing) Reset() {
	g.wait, g.dueAt = 0, time.Time{}
}

func (g *Growing) FollowsFailure() bool {
	return g.wait > 0
}

func (g *Growing) IsDue(now time.Time) bool {
	return g.FollowsFailure() && !now.Before(g.dueAt)
}

func (g *Growing) HoldsBack(now time.Time) bool {
	return g.FollowsFailure() && now.Before(g.dueAt)
}

func (g *Growing) Wait() time.Duration {
	return g.wait
}

func (g *Growing) DueAt() time.Time {
	return g.dueAt
}
