package loop

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/hellosyed/metrics-autoscaler/internal/decide"
	"github.com/hellosyed/metrics-autoscaler/internal/scale"
)

type fakeSource struct {
	load float64
	err  error
}

func (f *fakeSource) Load(context.Context) (float64, error) { return f.load, f.err }

type fakeTarget struct {
	replicas       int32
	getErr, setErr error
	sets           int
}

func (f *fakeTarget) Get(context.Context) (scale.Scale, error) {
	return scale.Scale{Replicas: f.replicas}, f.getErr
}

func (f *fakeTarget) Set(_ context.Context, _ scale.Scale, replicas int32) error {
	f.sets++
	if f.setErr == nil {
		f.replicas = replicas
	}
	return f.setErr
}

var errDown = errors.New("down")

func newLoop(source *fakeSource, target *fakeTarget) *Loop {
	cfg := decide.Config{
		TargetPerReplica: 100, Min: 1, Max: 10, Tolerance: 0.1,
		Up: decide.Limit{Replicas: 2, Period: time.Minute},
	}
	return &Loop{
		Config: cfg, Interval: time.Second, Timeout: time.Second, Source: source, Target: target,
		Metrics: NewMetrics(prometheus.NewRegistry(), cfg), Log: slog.New(slog.DiscardHandler),
	}
}

func TestPollScales(t *testing.T) {
	target := &fakeTarget{replicas: 1}
	l := newLoop(&fakeSource{load: 1000}, target)
	now := time.Now()

	l.Poll(t.Context(), now)
	l.Poll(t.Context(), now.Add(time.Second)) // held back by the limit
	if target.replicas != 3 || target.sets != 1 {
		t.Errorf("got %d replicas after %d updates, want 3 after 1", target.replicas, target.sets)
	}
	if n := testutil.ToFloat64(l.Metrics.scales.WithLabelValues("up")); n != 1 {
		t.Errorf("counted %v scale-ups, want 1", n)
	}
	if n := testutil.ToFloat64(l.Metrics.replicas.WithLabelValues("wanted")); n != 10 {
		t.Errorf("the metric says that %v replicas are wanted, want 10", n)
	}
}

func TestPollHoldsWithoutLoad(t *testing.T) {
	target := &fakeTarget{replicas: 5}
	l := newLoop(&fakeSource{err: errDown}, target)
	l.Poll(t.Context(), time.Now())
	if target.sets != 0 {
		t.Error("it scaled without knowing the load")
	}
	if n := testutil.ToFloat64(l.Metrics.errors.WithLabelValues("prometheus")); n != 1 {
		t.Errorf("counted %v errors, want 1", n)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	target := &fakeTarget{replicas: 1}
	l := newLoop(&fakeSource{load: 1000}, target)
	l.DryRun = true
	now := time.Now()
	for i := range 3 {
		l.Poll(t.Context(), now.Add(time.Duration(i)*time.Second))
		// A made-up change must not use up the rate limit.
		if n := testutil.ToFloat64(l.Metrics.replicas.WithLabelValues("target")); n != 3 {
			t.Errorf("poll %d: the target is %v, want 3", i, n)
		}
	}
	if target.sets != 0 || testutil.ToFloat64(l.Metrics.scales.WithLabelValues("up")) != 0 {
		t.Error("a dry run scaled")
	}
}

func TestFailedUpdateIsTriedAgain(t *testing.T) {
	target := &fakeTarget{replicas: 1, setErr: errDown}
	l := newLoop(&fakeSource{load: 1000}, target)
	now := time.Now()
	l.Poll(t.Context(), now)
	target.setErr = nil
	l.Poll(t.Context(), now.Add(time.Second))
	if target.replicas != 3 {
		t.Errorf("got %d replicas, want 3: the failed update must not count for the limit", target.replicas)
	}
}

func TestPollWithoutKubernetes(t *testing.T) {
	target := &fakeTarget{getErr: errDown}
	l := newLoop(&fakeSource{load: 1000}, target)
	l.Poll(t.Context(), time.Now())
	if target.sets != 0 {
		t.Error("it scaled without knowing the replica count")
	}
	if n := testutil.ToFloat64(l.Metrics.errors.WithLabelValues("kubernetes")); n != 1 {
		t.Errorf("counted %v errors, want 1", n)
	}
}

func TestHealthy(t *testing.T) {
	l := newLoop(&fakeSource{err: errDown}, &fakeTarget{replicas: 1})
	status := func() int {
		w := httptest.NewRecorder()
		l.Healthy(w, nil)
		return w.Code
	}
	l.Poll(t.Context(), time.Now())
	if status() != http.StatusOK {
		t.Error("unhealthy because Prometheus is down")
	}
	l.Poll(t.Context(), time.Now().Add(-time.Hour))
	if status() != http.StatusServiceUnavailable {
		t.Error("healthy although the last poll was an hour ago")
	}
}

func TestRunStops(t *testing.T) {
	target := &fakeTarget{replicas: 1}
	l := newLoop(&fakeSource{load: 1000}, target)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	l.Run(ctx)
	if target.replicas != 3 {
		t.Errorf("got %d replicas, want 3: the first poll is right at the start", target.replicas)
	}
}
