# metrics-autoscaler

A small Prometheus autoscaler for Kubernetes in Go, written to be read. It polls one query, works out how many replicas the load needs, and updates one Deployment.

**Don't run it in production.** Use the [HorizontalPodAutoscaler](https://kubernetes.io/docs/concepts/workloads/autoscaling/horizontal-pod-autoscale/) (HPA) with a [metrics adapter](https://github.com/kubernetes-sigs/prometheus-adapter), or [KEDA](https://keda.sh). [They do more, and do it better](#compared-with-hpa-and-keda). This program is for seeing how such a thing decides: the whole decision is one pure function in [`decide.go`](internal/decide/decide.go).

It also shows why the rules are there. This is the same load on three autoscalers, in a [simulation](docs/simulation.md) that uses the real decision code:

![Replicas over 45 simulated minutes for three autoscalers. The naive one changes the count 80 times, the one with a tolerance 19 times, the one with a scale-down window as well 11 times.](docs/flapping.svg)

The blog post [Why a naive autoscaler flaps](docs/post.md) explains the picture.

## Try it

You need [Go](https://go.dev/) 1.27, Docker, [kind](https://kind.sigs.k8s.io/), kubectl and jq.

```bash
make test     # unit tests, without a cluster
make simulate # writes docs/simulation.md and the chart
make up       # kind with the autoscaler, Prometheus and a made-up load
make e2e      # scales a real Deployment up and down, about 3 minutes
make down
```

`make up` keeps its kubeconfig in `.local/`, and never reads or changes yours.

## How it decides

Every 15 seconds, these rules apply in this order. The log line and the metric of each decision name the rule that had the last word.

| Rule | Reason in the log |
| --- | --- |
| The Deployment has 0 replicas: somebody turned it off, so leave it alone. | `paused` |
| The count is outside `-min` and `-max`: go to the bound at once. | `out-of-bounds` |
| The load is missing, too old, negative or not a number: change nothing. | `no-metric` |
| The load is within `-tolerance` of the target: change nothing. | `within-tolerance` |
| Otherwise the load wants `ceil(load / target-per-replica)` replicas, within the bounds. | `follows-load`, `at-bound` |
| Scaling down goes no lower than the most that was wanted during `-scale-down-window`. | `stabilizing` |
| No more replicas are added or removed per period than the rate limits allow. | `rate-limited` |

The load must be a **total**, such as `sum(rate(http_requests_total{app="web"}[1m]))`, and not an average per pod. A total doesn't change when the replica count does.

### When it doesn't know the load

- **Old data counts as no data.** Prometheus answers an instant query with samples that are up to 5 minutes old, and doesn't say so. The autoscaler sends `-max-age` along as `lookback_delta`, so Prometheus leaves out anything older.
- **No data never removes replicas**, neither during the gap nor right after it. The one exception is a count above `-max`, which always goes down to it. When the metric is back, the scale-down window starts again. The same goes for a restart.
- **Partial data is refused.** If Prometheus returns a warning, or more than one series, the load counts as unknown.

Don't add `or vector(0)` to the query. It turns "no data" into "no load", and that scales down to the minimum.

## Use it on a cluster

For a test cluster only. No image is published, so build one:

```bash
docker build --tag metrics-autoscaler:dev .
```

Set the name of your Deployment in [`deploy/rbac.yaml`](deploy/rbac.yaml) and [`deploy/deployment.yaml`](deploy/deployment.yaml), and the query, the target and the address of Prometheus in the second file. Then, in the namespace of the Deployment:

```bash
kubectl apply -k deploy
```

It starts with `-dry-run`, which logs what it would do. Remove the flag when you agree with the log. Delete any HPA for the same Deployment first, or the two will fight.

It may `get` and `update` the `scale` subresource of that one Deployment, and nothing else. It can't change the image, read the pods, or scale anything else. The end-to-end test checks this.

### Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `-deployment` | required | Deployment to scale |
| `-prometheus-url` | required | Base URL of Prometheus |
| `-query` | required | PromQL for the total load, as a single number |
| `-target-per-replica` | required | Load that one replica should carry |
| `-namespace` | `default` | Namespace of the Deployment |
| `-min`, `-max` | `1`, `10` | Bounds of the replica count |
| `-tolerance` | `0.1` | Do nothing while the load is within 10% of the target |
| `-scale-down-window` | `5m` | Remove only replicas that weren't needed for this long |
| `-up-replicas`, `-up-percent`, `-up-period` | `4`, `100`, `1m` | Add up to 4 replicas or 100% per minute, whichever is more |
| `-down-replicas`, `-down-percent`, `-down-period` | `1`, `10`, `1m` | The same for removing them. Set both numbers to 0 for no limit |
| `-max-age` | `1m` | Ignore samples that are older than this. Use at least twice your scrape interval |
| `-interval`, `-timeout` | `15s`, `5s` | Time between decisions, and time limit for each request |
| `-dry-run` | off | Log and count decisions, but change nothing |
| `-listen` | `:8080` | Address for `/metrics` and `/healthz` |
| `-kubeconfig` | | Path of a kubeconfig file. Without it, only the pod's service account is used, never your current context |

### Metrics

| Metric | Meaning |
| --- | --- |
| `autoscaler_load` | The load from the last poll, NaN if it was unknown |
| `autoscaler_replicas{kind}` | `current`, `wanted` by the load, `target` after all rules, `min` and `max` |
| `autoscaler_decisions_total{reason}` | Decisions, by the rule that had the last word |
| `autoscaler_scales_total{direction}` | Changes that went through, `up` or `down` |
| `autoscaler_errors_total{source}` | Failed requests to `prometheus` or `kubernetes`. No data counts as a failure |

Alert on `rate(autoscaler_decisions_total{reason="no-metric"}[5m]) > 0`. An autoscaler that holds still looks just like one with nothing to do.

## Compared with HPA and KEDA

| | This | HPA with an adapter | KEDA |
| --- | --- | --- | --- |
| Runs in | One pod per Deployment | The control plane, plus the adapter | An operator that creates an HPA for you |
| Metrics | One Prometheus query | CPU, memory, and several others at once | Dozens of sources, several at once |
| Scales | Deployments | Anything with a scale subresource | The same, and jobs |
| Scale to zero | No | Only as an opt-in for some metrics | Yes |
| Looks at which pods are ready | No | For CPU, memory and metrics per pod. Not for an external total with a target per pod, which works like this program | The same, because it feeds the HPA an external metric |
| Leader election | No | Yes | Yes |
| Tolerance, scale-down window, rate limits | Yes | Yes, with more options | Yes, through the HPA |
| Empty Prometheus result | Holds | An error, so it holds | Counts as 0, unless you set `ignoreNullValues: "false"` |
| Lines of Go to read | About 800 | Thousands | Thousands |

The order of the rules, the tolerance, the window and the rate limits follow the HPA. If you want to read the original next, start with [`horizontal.go`](https://github.com/kubernetes/kubernetes/blob/v1.38.0/pkg/controller/podautoscaler/horizontal.go) and [`replica_calculator.go`](https://github.com/kubernetes/kubernetes/blob/v1.38.0/pkg/controller/podautoscaler/replica_calculator.go).

## Limits

- One Deployment, one query and one replica per process, without leader election.
- The scale-down window and the rate limits are kept in memory. A restart starts the window again, and forgets the changes that count towards the limits.
- If some of your pods aren't scraped, `sum()` is too low, and Prometheus gives no warning. The scale-down window only hides that for a while.
- `-max-age` works for plain metrics. `rate(x[1m])` looks back 1 minute whatever the maximum age is, so keep that range short.
- `lookback_delta` needs a Prometheus that knows it. An older one, or another server with the same API, may ignore it without an error.
- It can't log in to Prometheus.

## What is tested

- Table tests and random runs for the decision, tests against fake servers for the clients.
- The simulation runs on every push, and must give the numbers in the docs. Another test runs it with 50 loads.
- CI starts kind and a real Prometheus, and scales a Deployment from 2 to 9 replicas and back in rate-limited steps. It checks the scale-down window, a stale metric, a Prometheus that is down, the dry run and the RBAC rules.

It has never run in production.

## License

[Apache 2.0](LICENSE)
