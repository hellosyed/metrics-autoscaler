// Package sim runs autoscalers against a made-up load, to show what each rule is
// worth. The load and the pods are simulated. The decisions are not: they come from
// the same code that scales a real Deployment.
package sim

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/hellosyed/metrics-autoscaler/internal/decide"
)

// The made-up service.
const (
	Length   = 45 * time.Minute
	Poll     = 15 * time.Second // time between two decisions
	Average  = 30 * time.Second // the metric is the mean load over this time
	PodStart = 30 * time.Second // time until a new replica takes requests
	Target   = 100.0            // requests per second that one replica should carry
	Capacity = 125.0            // requests per second that one replica can carry
	Min      = 2
	Max      = 40
)

var start = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// Load returns the requests per second for every second. It is 600 at first, 1,400
// from minute 10 to minute 25, and 600 again. On top of that it drifts by about 12%
// over a minute or so, and jitters by 5% from second to second.
func Load(seed uint64) []float64 {
	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // it has to be repeatable, not secret
	const keep, drift, jitter = 0.98, 0.12, 0.05
	load := make([]float64, int(Length.Seconds()))
	var wave float64
	for i := range load {
		wave = keep*wave + drift*math.Sqrt(1-keep*keep)*random.NormFloat64()
		level := 600.0
		if minute := i / 60; minute >= 10 && minute < 25 {
			level = 1400
		}
		load[i] = max(0, level*(1+wave+jitter*random.NormFloat64()))
	}
	return load
}

// Autoscaler returns the new replica count. ready is how many of the current replicas
// take requests by now.
type Autoscaler func(now time.Time, load float64, current, ready int32) int32

// PerPod is the naive autoscaler: it takes the average load per ready pod, and
// multiplies the current replica count by how far that is from the target.
func PerPod() Autoscaler {
	return func(_ time.Time, load float64, current, ready int32) int32 {
		average := load / float64(ready)
		return max(Min, min(Max, int32(math.Ceil(float64(current)*average/Target))))
	}
}

// Rules is the real thing, with the given settings.
func Rules(cfg decide.Config) Autoscaler {
	var state decide.State
	return func(now time.Time, load float64, current, _ int32) int32 {
		var d decide.Decision
		d, state = decide.Decide(cfg, state, decide.Input{Now: now, Current: current, Load: load, LoadKnown: true})
		if d.Target != current {
			state = state.Scaled(now, current, d.Target)
		}
		return d.Target
	}
}

// Result is what happened in one run.
type Result struct {
	Replicas       []int32 // for every second
	Changes        int     // how often the replica count changed
	Turns          int     // how often it changed in the other direction than before
	Started        int     // pods started after the beginning
	ReplicaMinutes float64
	Overloaded     time.Duration // time with more load than the ready pods can carry
}

// Run simulates one autoscaler, starting with 6 replicas.
func Run(load []float64, scale Autoscaler) Result {
	replicas, ready := int32(6), int32(6)
	var starting []int // for each pod that isn't ready, the second at which it will be
	var r Result
	lastDirection := 0

	for i := range load {
		for len(starting) > 0 && starting[0] <= i {
			starting = starting[1:]
			ready++
		}
		if every := int(Poll.Seconds()); i > 0 && i%every == 0 {
			next := scale(start.Add(time.Duration(i)*time.Second), mean(load, i), replicas, ready)
			direction := 0
			for ; replicas < next; replicas++ {
				starting = append(starting, i+int(PodStart.Seconds()))
				r.Started++
				direction = 1
			}
			for ; replicas > next; replicas-- {
				// Pods that aren't ready yet go first, as in a ReplicaSet.
				if n := len(starting); n > 0 {
					starting = starting[:n-1]
				} else {
					ready--
				}
				direction = -1
			}
			if direction != 0 {
				r.Changes++
				if lastDirection == -direction {
					r.Turns++
				}
				lastDirection = direction
			}
		}
		r.Replicas = append(r.Replicas, replicas)
		r.ReplicaMinutes += float64(replicas) / 60
		if load[i] > float64(ready)*Capacity {
			r.Overloaded += time.Second
		}
	}
	return r
}

// mean is the mean load over the time before second i.
func mean(load []float64, i int) float64 {
	from := max(0, i-int(Average.Seconds()))
	var sum float64
	for _, l := range load[from:i] {
		sum += l
	}
	return sum / float64(i-from)
}

// Case is one autoscaler to compare.
type Case struct {
	Name string
	New  func() Autoscaler
}

// Cases adds one rule after the other. The last one has the default settings of the
// command, apart from the bounds.
func Cases() []Case {
	cfg := decide.Config{TargetPerReplica: Target, Min: Min, Max: Max}
	rules := func(cfg decide.Config) func() Autoscaler {
		return func() Autoscaler { return Rules(cfg) }
	}
	cases := []Case{{"Naive: load per pod", PerPod}, {"Total load", rules(cfg)}}
	cfg.Tolerance = 0.1
	cases = append(cases, Case{"+ 10% tolerance", rules(cfg)})
	cfg.ScaleDownWindow = 5 * time.Minute
	cases = append(cases, Case{"+ 5 min scale-down window", rules(cfg)})
	cfg.Up = decide.Limit{Replicas: 4, Percent: 100, Period: time.Minute}
	cfg.Down = decide.Limit{Replicas: 1, Percent: 10, Period: time.Minute}
	return append(cases, Case{"+ rate limits", rules(cfg)})
}
