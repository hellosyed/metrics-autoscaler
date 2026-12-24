// Package loop connects the decision to the world: read the load, read the replica
// count, decide, and set the new count.
package loop

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/hellosyed/metrics-autoscaler/internal/decide"
	"github.com/hellosyed/metrics-autoscaler/internal/scale"
)

// Source says how high the load is.
type Source interface {
	Load(ctx context.Context) (float64, error)
}

// Target is what gets scaled.
type Target interface {
	Get(ctx context.Context) (scale.Scale, error)
	Set(ctx context.Context, from scale.Scale, replicas int32) error
}

// Loop polls at a fixed interval.
type Loop struct {
	Config   decide.Config
	Interval time.Duration
	Timeout  time.Duration // for each request
	DryRun   bool
	Source   Source
	Target   Target
	Metrics  *Metrics
	Log      *slog.Logger

	state    decide.State
	lastPoll atomic.Int64 // Unix time in nanoseconds
}

// Run polls until the context ends.
func (l *Loop) Run(ctx context.Context) {
	ticker := time.NewTicker(l.Interval)
	defer ticker.Stop()
	for {
		l.Poll(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Poll makes one decision and carries it out. Nothing is retried here: the next poll
// is soon, and it will know more.
func (l *Loop) Poll(ctx context.Context, now time.Time) {
	defer l.lastPoll.Store(now.UnixNano())

	load, loadErr := l.load(ctx)
	if loadErr != nil {
		l.Metrics.errors.WithLabelValues("prometheus").Inc()
		l.Log.Warn("The load is unknown", "error", loadErr)
	}
	l.Metrics.load.Set(load)

	// The replica count is read last, to leave little time for others to change it.
	current, err := l.get(ctx)
	if err != nil {
		l.Metrics.errors.WithLabelValues("kubernetes").Inc()
		l.Log.Error("Can't read the replica count", "error", err)
		return
	}

	decision, state := decide.Decide(l.Config, l.state, decide.Input{
		Now: now, Current: current.Replicas, Load: load, LoadKnown: loadErr == nil,
	})
	l.state = state
	l.Metrics.observe(decision)
	log := l.Log.With("load", load, "current", decision.Current, "wanted", decision.Wanted,
		"target", decision.Target, "reason", decision.Reason)

	switch {
	case decision.Target == decision.Current:
		log.Info("No change")
	case l.DryRun:
		log.Info("Would scale, but this is a dry run")
	default:
		if err := l.set(ctx, current, decision.Target); err != nil {
			l.Metrics.errors.WithLabelValues("kubernetes").Inc()
			log.Error("Can't scale", "error", err)
			return
		}
		l.state = l.state.Scaled(now, decision.Current, decision.Target)
		l.Metrics.scaled(decision)
		log.Info("Scaled")
	}
}

// Healthy answers a liveness probe. It fails if the loop hangs. It doesn't fail if
// Prometheus is down, because a restart wouldn't help with that.
func (l *Loop) Healthy(w http.ResponseWriter, _ *http.Request) {
	last := l.lastPoll.Load()
	if last != 0 && time.Since(time.Unix(0, last)) > 3*(l.Interval+3*l.Timeout) {
		http.Error(w, "the last poll was too long ago", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (l *Loop) load(ctx context.Context) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	load, err := l.Source.Load(ctx)
	if err != nil {
		return math.NaN(), err
	}
	return load, nil
}

func (l *Loop) get(ctx context.Context) (scale.Scale, error) {
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	return l.Target.Get(ctx)
}

func (l *Loop) set(ctx context.Context, from scale.Scale, replicas int32) error {
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	return l.Target.Set(ctx, from, replicas)
}
