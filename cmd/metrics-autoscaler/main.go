// Command metrics-autoscaler scales one Deployment by one Prometheus query.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/hellosyed/metrics-autoscaler/internal/decide"
	"github.com/hellosyed/metrics-autoscaler/internal/loop"
	"github.com/hellosyed/metrics-autoscaler/internal/prom"
	"github.com/hellosyed/metrics-autoscaler/internal/scale"
)

type options struct {
	namespace, deployment string
	prometheus, query     string
	maxAge                time.Duration
	interval, timeout     time.Duration
	dryRun                bool
	listen, kubeconfig    string
	scaling               decide.Config
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stderr)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "metrics-autoscaler:", err)
		os.Exit(1) //nolint:gocritic // stop only restores the signal handlers
	}
}

func parse(args []string, output io.Writer) (options, error) {
	var o options
	f := flag.NewFlagSet("metrics-autoscaler", flag.ContinueOnError)
	f.SetOutput(output)

	f.StringVar(&o.namespace, "namespace", "default", "namespace of the Deployment")
	f.StringVar(&o.deployment, "deployment", "", "name of the Deployment to scale (required)")
	f.StringVar(&o.prometheus, "prometheus-url", "", "base URL of Prometheus (required)")
	f.StringVar(&o.query, "query", "", "PromQL for the total load, as a single number (required)")
	f.DurationVar(&o.maxAge, "max-age", time.Minute, "ignore samples that are older than this")
	f.DurationVar(&o.interval, "interval", 15*time.Second, "time between two decisions")
	f.DurationVar(&o.timeout, "timeout", 5*time.Second, "time limit for each request")
	f.BoolVar(&o.dryRun, "dry-run", false, "log and count decisions, but change nothing")
	f.StringVar(&o.listen, "listen", ":8080", "address for /metrics and /healthz")
	f.StringVar(&o.kubeconfig, "kubeconfig", "", "path of a kubeconfig file; without it, the pod's service account is used")

	c := &o.scaling
	f.Float64Var(&c.TargetPerReplica, "target-per-replica", 0, "load that one replica should carry (required)")
	replicas := func(p *int32, name string, value int, usage string) {
		*p = int32(value) //nolint:gosec // only small constants from below
		f.Func(name, fmt.Sprintf("%s (default %d)", usage, value), func(s string) error {
			n, err := strconv.ParseInt(s, 10, 32)
			*p = int32(n)
			return err
		})
	}
	replicas(&c.Min, "min", 1, "fewest replicas")
	replicas(&c.Max, "max", 10, "most replicas")
	f.Float64Var(&c.Tolerance, "tolerance", 0.1, "do nothing while the load is this close to the target, as a share of it")
	f.DurationVar(&c.ScaleDownWindow, "scale-down-window", 5*time.Minute, "remove only replicas that weren't needed for this long")
	replicas(&c.Up.Replicas, "up-replicas", 4, "add up to this many replicas per -up-period")
	replicas(&c.Up.Percent, "up-percent", 100, "or up to this percentage, if that is more")
	f.DurationVar(&c.Up.Period, "up-period", time.Minute, "period of the scale-up limit")
	replicas(&c.Down.Replicas, "down-replicas", 1, "remove up to this many replicas per -down-period")
	replicas(&c.Down.Percent, "down-percent", 10, "or up to this percentage, if that is more")
	f.DurationVar(&c.Down.Period, "down-period", time.Minute, "period of the scale-down limit")

	if err := f.Parse(args); err != nil {
		return o, err
	}
	return o, o.validate(f.Args())
}

func (o options) validate(rest []string) error {
	var errs []error
	for name, value := range map[string]string{"-deployment": o.deployment, "-prometheus-url": o.prometheus, "-query": o.query} {
		if value == "" {
			errs = append(errs, fmt.Errorf("%s is required", name))
		}
	}
	if len(rest) > 0 {
		errs = append(errs, fmt.Errorf("unexpected argument %q", rest[0]))
	}
	if o.interval <= 0 || o.timeout <= 0 || o.maxAge <= 0 {
		errs = append(errs, errors.New("-interval, -timeout and -max-age must be above 0"))
	}
	// A poll makes up to three requests. Slower polls than this would leave the
	// window empty, and then nothing ever scales down.
	if w, slowest := o.scaling.ScaleDownWindow, o.interval+3*o.timeout; w > 0 && w <= slowest {
		errs = append(errs, fmt.Errorf("-scale-down-window must be 0 or longer than the slowest poll, %s (-interval plus three times -timeout)", slowest))
	}
	return errors.Join(append(errs, o.scaling.Validate())...)
}

func run(ctx context.Context, args []string, output io.Writer) error {
	o, err := parse(args, output)
	if err != nil {
		return err
	}

	// An empty path means the service account of the pod. The usual kubeconfig is
	// never used on its own, so a test on a laptop can't scale the wrong cluster.
	var config *rest.Config
	if o.kubeconfig == "" {
		config, err = rest.InClusterConfig()
	} else {
		config, err = clientcmd.BuildConfigFromFlags("", o.kubeconfig)
	}
	if err != nil {
		return err
	}
	target, err := scale.New(config, o.namespace, o.deployment)
	if err != nil {
		return err
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	log := slog.New(slog.NewTextHandler(output, nil))
	l := &loop.Loop{
		Config: o.scaling, Interval: o.interval, Timeout: o.timeout, DryRun: o.dryRun,
		Source:  prom.Query{URL: o.prometheus, Expr: o.query, MaxAge: o.maxAge, Client: &http.Client{}},
		Target:  target,
		Metrics: loop.NewMetrics(registry, o.scaling),
		Log:     log,
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", l.Healthy)
	server := &http.Server{Addr: o.listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		failed <- server.ListenAndServe()
		cancel()
	}()

	log.Info("Started", "namespace", o.namespace, "deployment", o.deployment, "dry_run", o.dryRun)
	l.Run(ctx)
	select {
	case err := <-failed:
		return err
	default:
	}
	log.Info("Stopped")
	return nil
}
