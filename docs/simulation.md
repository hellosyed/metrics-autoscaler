# Simulation results

Written by `make simulate`. Don't edit it by hand: a test compares it with a new run.

The load and the pods are simulated, the decisions come from [`decide.go`](../internal/decide/decide.go). The settings are in [`sim.go`](../internal/sim/sim.go).

## One run

Seed 1, 45 simulated minutes.

| Autoscaler | Changes | Turns | Pods started | Replica-minutes | Overloaded |
| --- | ---: | ---: | ---: | ---: | ---: |
| Naive: load per pod | 80 | 38 | 78 | 434 | 76 s |
| Total load | 51 | 32 | 35 | 413 | 76 s |
| + 10% tolerance | 19 | 10 | 19 | 401 | 119 s |
| + 5 min scale-down window | 11 | 3 | 13 | 485 | 70 s |
| + rate limits | 12 | 3 | 11 | 494 | 60 s |

## 200 runs

The median of each column, over seeds 1 to 200.

| Autoscaler | Changes | Turns | Pods started | Replica-minutes | Overloaded |
| --- | ---: | ---: | ---: | ---: | ---: |
| Naive: load per pod | 88 | 39 | 75 | 432 | 102 s |
| Total load | 63 | 35 | 39 | 411 | 105 s |
| + 10% tolerance | 28 | 16 | 24 | 399 | 142 s |
| + 5 min scale-down window | 8 | 1 | 11 | 485 | 62 s |
| + rate limits | 12 | 1 | 11 | 496 | 65 s |

**Turns** counts how often the replica count changed direction. **Overloaded** is the time with more load than the ready pods can carry.
