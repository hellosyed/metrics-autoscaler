// Package decide works out how many replicas a workload should have.
//
// It is a pure function: no clock, no network and no logging. Everything it knows
// comes in as an argument, and everything it wants to remember goes out as a result.
package decide

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Config says how to scale.
type Config struct {
	// TargetPerReplica is how much load one replica should carry.
	TargetPerReplica float64
	// Min and Max are the bounds of the replica count.
	Min, Max int32
	// Tolerance is how far the load may be from the target, as a share of it,
	// before anything happens. 0.1 means 10%.
	Tolerance float64
	// ScaleDownWindow is how long the load has to stay low before replicas are
	// removed. Zero removes them at once. Otherwise, call Decide at least twice in
	// each window: with nothing in it, every call looks like the first one.
	ScaleDownWindow time.Duration
	// Up and Down limit how fast the replica count changes.
	Up, Down Limit
}

// Limit allows a change of Replicas or of Percent, whichever is more, in any Period.
// If both are zero there is no limit.
type Limit struct {
	Replicas int32
	Percent  int32
	Period   time.Duration
}

// Validate reports every setting that makes no sense.
func (c Config) Validate() error {
	var errs []error
	check := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	check(c.TargetPerReplica > 0 && !math.IsInf(c.TargetPerReplica, 0), "the target per replica must be above 0")
	check(c.Min >= 1, "the minimum must be at least 1")
	check(c.Max >= c.Min, "the maximum must not be below the minimum")
	check(c.Tolerance >= 0 && c.Tolerance < 1, "the tolerance must be from 0 up to, but not including, 1")
	check(c.ScaleDownWindow >= 0, "the scale-down window must not be negative")
	for name, l := range map[string]Limit{"up": c.Up, "down": c.Down} {
		check(l.Replicas >= 0 && l.Percent >= 0, "the scale-%s limit must not be negative", name)
		check(l.none() || l.Period > 0, "the scale-%s limit needs a period", name)
	}
	return errors.Join(errs...)
}

// Input is what is known at one moment.
type Input struct {
	Now time.Time
	// Current is the replica count that is asked for now.
	Current int32
	// Load is the total over all replicas, such as requests per second. It is a
	// total and not an average per replica, because it then doesn't change when
	// the replica count does.
	Load float64
	// LoadKnown is false if the metric is missing or too old.
	LoadKnown bool
}

// Reason says which rule had the last word.
type Reason string

// The reasons, in the order in which the rules apply.
const (
	Paused          Reason = "paused"           // the replica count is 0, so somebody turned it off
	OutOfBounds     Reason = "out-of-bounds"    // the replica count was outside Min and Max
	NoMetric        Reason = "no-metric"        // the load is unknown or makes no sense
	WithinTolerance Reason = "within-tolerance" // the load is close enough to the target
	Stabilizing     Reason = "stabilizing"      // the load was higher a short while ago
	RateLimited     Reason = "rate-limited"     // on the way, but not all at once
	AtBound         Reason = "at-bound"         // Min or Max keeps it from following the load
	FollowsLoad     Reason = "follows-load"     // nothing got in the way
)

// Reasons lists every reason.
var Reasons = []Reason{
	Paused, OutOfBounds, NoMetric, WithinTolerance, Stabilizing, RateLimited, AtBound, FollowsLoad,
}

// Decision is the answer.
type Decision struct {
	// Current is the replica count from the input.
	Current int32
	// Wanted is what the load alone asks for, within Min and Max.
	Wanted int32
	// Target is the replica count to set now.
	Target int32
	Reason Reason
}

// State is what one decision has to remember for the next. The zero value is a
// fresh start.
type State struct {
	wanted  []sample // what the load asked for, over the scale-down window
	changes []sample // by how much the replica count changed, for the rate limits
}

type sample struct {
	at       time.Time
	replicas int32
}

// Decide returns the replica count to set now, and the state for the next call.
func Decide(cfg Config, state State, in Input) (Decision, State) {
	state = state.prune(cfg, in.Now)
	hold := func(r Reason) Decision {
		return Decision{Current: in.Current, Wanted: in.Current, Target: in.Current, Reason: r}
	}

	if in.Current == 0 {
		return hold(Paused), State{}
	}
	// The bounds apply at once, even if the load is unknown.
	if bounded := clamp(in.Current, cfg.Min, cfg.Max); bounded != in.Current {
		return Decision{Current: in.Current, Wanted: bounded, Target: bounded, Reason: OutOfBounds}, state
	}

	// Nothing is known about the last few minutes: this is the first call, or there
	// was a long gap. Assume that the current count was needed, so that a restart
	// doesn't cut the scale-down window short.
	if cfg.ScaleDownWindow > 0 && len(state.wanted) == 0 {
		state = state.remember(in.Now, in.Current)
	}

	if !in.LoadKnown || math.IsNaN(in.Load) || math.IsInf(in.Load, 0) || in.Load < 0 {
		// Not knowing the load is no reason to remove replicas, now or right after.
		return hold(NoMetric), state.remember(in.Now, in.Current)
	}

	usage := in.Load / (float64(in.Current) * cfg.TargetPerReplica)
	if math.Abs(usage-1) <= cfg.Tolerance {
		return hold(WithinTolerance), state.remember(in.Now, in.Current)
	}

	unbounded := replicasFor(in.Load, cfg.TargetPerReplica)
	d := Decision{Current: in.Current, Wanted: clamp(unbounded, cfg.Min, cfg.Max), Reason: FollowsLoad}
	if d.Wanted != unbounded {
		d.Reason = AtBound
	}
	d.Target = d.Wanted

	// The window remembers what the load asked for, not what came out in the end.
	// Remembering the outcome would keep the count up forever.
	state = state.remember(in.Now, d.Wanted)
	return d.stabilize(state).limit(cfg, state, in.Now), state
}

// Scaled records that the replica count really was changed. Call it only after the
// change went through, or the rate limits count changes that never happened.
func (s State) Scaled(now time.Time, from, to int32) State {
	s.changes = append(slices.Clone(s.changes), sample{now, to - from})
	return s
}

// stabilize keeps replicas that the load asked for at any time in the scale-down
// window. It never adds any, so scaling up doesn't wait.
func (d Decision) stabilize(state State) Decision {
	if d.Target >= d.Current {
		return d
	}
	highest := d.Target
	for _, w := range state.wanted {
		highest = max(highest, w.replicas)
	}
	if kept := min(highest, d.Current); kept > d.Target {
		d.Target, d.Reason = kept, Stabilizing
	}
	return d
}

// limit slows the change down to what the rate limits allow. They count from the
// replica count at the start of the period, so that calling Decide more often doesn't
// make it scale faster.
func (d Decision) limit(cfg Config, state State, now time.Time) Decision {
	target := d.Target
	switch {
	case d.Target > d.Current && !cfg.Up.none():
		start := state.replicasAt(now.Add(-cfg.Up.Period), d.Current)
		target = clamp(d.Target, d.Current, max(d.Current, start+cfg.Up.step(start)))
	case d.Target < d.Current && !cfg.Down.none():
		start := state.replicasAt(now.Add(-cfg.Down.Period), d.Current)
		target = clamp(d.Target, min(d.Current, start-cfg.Down.step(start)), d.Current)
	}
	if target != d.Target {
		d.Target, d.Reason = target, RateLimited
	}
	return d
}

func (l Limit) none() bool { return l.Replicas == 0 && l.Percent == 0 }

// step is the biggest change in one period, starting from the given count. It rounds
// up: 10% of 3 replicas must not be 0, or it would never get anywhere.
func (l Limit) step(start int32) int32 {
	percent := math.Ceil(float64(start) * float64(l.Percent) / 100)
	return max(l.Replicas, toInt32(percent))
}

// replicasAt works out the replica count at an earlier time by undoing the changes
// made since.
func (s State) replicasAt(t time.Time, current int32) int32 {
	for _, c := range s.changes {
		if c.at.After(t) {
			current -= c.replicas
		}
	}
	return current
}

func (s State) remember(now time.Time, wanted int32) State {
	s.wanted = append(slices.Clone(s.wanted), sample{now, wanted})
	return s
}

// prune drops what is too old to matter.
func (s State) prune(cfg Config, now time.Time) State {
	keep := func(all []sample, age time.Duration) []sample {
		var kept []sample
		for _, x := range all {
			if now.Sub(x.at) < age {
				kept = append(kept, x)
			}
		}
		return kept
	}
	return State{
		wanted:  keep(s.wanted, cfg.ScaleDownWindow),
		changes: keep(s.changes, max(cfg.Up.Period, cfg.Down.Period)),
	}
}

// replicasFor is the smallest count that carries the load. The tiny subtraction
// stops a rounding error such as 3.0000000000000004 from adding a replica.
func replicasFor(load, targetPerReplica float64) int32 {
	return toInt32(math.Ceil(load/targetPerReplica - 1e-9))
}

func toInt32(f float64) int32 { return int32(min(f, math.MaxInt32/2)) }

func clamp(n, low, high int32) int32 { return max(low, min(n, high)) }
