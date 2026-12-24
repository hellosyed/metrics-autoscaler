# Why a naive autoscaler flaps

*Draft.*

An autoscaler looks like one line of arithmetic. Measure the load, divide it by what one replica can handle, and set the replica count. I wrote [a small one in Go](https://github.com/hellosyed/metrics-autoscaler) to see what happens if you stop there, and what each of the usual extra rules is worth.

The short answer: on the same load, the one-line version changed the replica count 80 times in 45 minutes. Measuring the total load and adding two rules brought that down to 11.

![Replicas over 45 simulated minutes for three autoscalers. The naive one jumps to 36 replicas when the load rises and changes the count 80 times. With a tolerance there are 19 changes, and with a scale-down window as well there are 11.](flapping.svg)

These numbers come from a simulation. The load and the pods are made up, but the rules are the same Go function that scales a real Deployment. The load is 600 requests per second, goes to 1,400 for 15 minutes, and comes back. It also drifts by about 12% and jitters by 5%, because real traffic is never a flat line. Each replica should handle 100 requests per second, and a new pod takes 30 seconds to start.

## The obvious formula

Here is the version most people would write first. Take the average load per pod, compare it with the target, and correct the replica count by the difference:

```
new replicas = current replicas × load per pod / target per pod
```

If each pod gets 200 requests per second and should get 100, you double the replicas. That is correct as long as every replica is running. Watch what it does when the load jumps at minute 10:

| Time | Load | Replicas | Ready | Load per ready pod | New replicas |
| --- | ---: | ---: | ---: | ---: | ---: |
| 10:15 | 1,055 | 6 | 6 | 176 | 11 |
| 10:30 | 1,476 | 11 | 6 | 246 | 28 |
| 10:45 | 1,410 | 28 | 11 | 128 | 36 |
| 11:00 | 1,395 | 36 | 28 | 50 | 18 |
| 11:15 | 1,451 | 18 | 18 | 81 | 15 |

The load needs 15 replicas. The autoscaler asked for 36 on the way there.

At 10:30, five new pods have been ordered and are still starting. The six old ones carry everything, so the load per pod is high. The formula multiplies that by 11, the count that already includes the new pods. The same shortage gets corrected twice. When the pods finally arrive there are far too many, and it throws them away again.

## Use a number that doesn't depend on you

The fix is to stop measuring something that the autoscaler itself changes. The total load is the same however many replicas share it:

```
new replicas = total load / target per replica
```

At 10:30 this gives 15, and at 10:45 it gives 15 again. The overshoot is gone. Pods started over the whole run drop from 78 to 35.

The Kubernetes HorizontalPodAutoscaler (HPA) supports averages per pod too, and avoids this trap in another way: it multiplies by the number of pods that are ready, not by the number that was asked for, and it is careful with pods that have just started.

But there are still 51 changes. The feedback is gone, and the noise is not. At 600 requests per second, a drift of 12% is enough to move the answer up and down by a replica, again and again.

## Ignore small differences

The next rule is a tolerance. If the load is within 10% of what the current replicas should carry, do nothing. That is also the default in the HPA.

It brings the changes down from 51 to 19. It can't do more than that, because it only filters small differences. Between minutes 13 and 17 the load wanders from about 1,700 down to 1,150 and back up to 1,350. The autoscaler follows: 15, 17, 15, 13, 12, 14. Each step is a fair answer to the load at that moment. Together they are flapping, and for each step up somebody waits for a pod that was there two minutes earlier.

## Scale up at once, scale down later

The two directions are not equally risky. With too few replicas, requests fail or get slow. With too many, you pay for some idle pods for a while. So the last rule treats them differently: scale up at once, but only remove a replica if it wasn't needed at any time in the last 5 minutes.

It needs very little code. Remember what the load asked for at every poll, and never go below the highest of the last 5 minutes:

```go
highest := d.Target
for _, w := range state.wanted {
	highest = max(highest, w.replicas)
}
if kept := min(highest, d.Current); kept > d.Target {
	d.Target, d.Reason = kept, Stabilizing
}
```

One detail matters here. The list holds what the load *asked for*, not what the autoscaler ended up doing. If you remember the outcome, the count stays high because it was high, and nothing ever scales down.

## What each rule is worth

| Autoscaler | Changes | Turns | Pods started | Replica-minutes | Overloaded |
| --- | ---: | ---: | ---: | ---: | ---: |
| Naive: load per pod | 80 | 38 | 78 | 434 | 76 s |
| Total load | 51 | 32 | 35 | 413 | 76 s |
| + 10% tolerance | 19 | 10 | 19 | 401 | 119 s |
| + 5 min scale-down window | 11 | 3 | 13 | 485 | 70 s |

"Turns" counts how often it changed direction, which is the flapping itself. "Overloaded" is the time with more load than the running pods could carry.

One run could be luck, so I repeated it with 200 different loads. The median number of turns went 39, 35, 16, 1.

None of this is free:

- **The tolerance costs some safety.** It saves changes by running a bit too small at times. The time with too much load went up, from 76 to 119 seconds.
- **The window costs money.** It used 485 replica-minutes instead of 401, which is 21% more. In return, the time with too much load fell to 70 seconds.

So the window isn't only cosmetic, but it is a trade, and the right length depends on what a pod costs you and how long it takes to start.

There is one more rule, a rate limit: add or remove only so many replicas per minute. With this load it hardly changed anything (12 changes, 3 turns), and that is fine. It is there for the day when the metric is wrong.

## When the metric is wrong

The formula is the easy part. I spent more care on what happens when there is no number to put into it.

**Old numbers look like new ones.** If you ask Prometheus for the current value of a metric, it may give you a sample that is up to 5 minutes old. The timestamp in the answer is the time of your query, so you can't tell. In the end-to-end test, the metric stops being updated, and the same query gives two different answers:

```
ok: a plain query gives 300, one with a maximum age gives no data
```

The difference is a parameter called `lookback_delta`, which sets how far back Prometheus may look for this one query.

**No data is not zero.** An autoscaler that reads "nothing" as "no load" scales down in the middle of a monitoring outage. This is easy to do by accident: `or vector(0)` in the query is enough. KEDA's Prometheus scaler also counts an empty result as 0 by default, and you have to set `ignoreNullValues: "false"` to make it an error.

**The moment after an outage is risky too.** After 10 minutes without data, a window of 5 minutes is empty, and an empty window holds nothing back. The first number that comes in could remove most of the replicas. So while the load is unknown, my version writes down the current count as if it was needed. The same goes for a restart.

## On a real cluster

The simulation shows the reasons, but not that it works. For that, CI starts a [kind](https://kind.sigs.k8s.io/) cluster with a real Prometheus and a metric that the test can set. All times are short so that the test ends in 3 minutes: it polls every 2 seconds, the window is 20 seconds, and it may move 2 replicas per 5 seconds.

This is the log after the load went from 200 to 900, and then to 300. I shortened the lines, and left out most of those without a change:

```
16:19:21 msg="No change" load=200 current=2 wanted=2 target=2 reason=within-tolerance
16:19:23 msg=Scaled      load=900 current=2 wanted=9 target=4 reason=rate-limited
16:19:29 msg=Scaled      load=900 current=4 wanted=9 target=6 reason=rate-limited
16:19:35 msg=Scaled      load=900 current=6 wanted=9 target=8 reason=rate-limited
16:19:41 msg=Scaled      load=900 current=8 wanted=9 target=9 reason=follows-load
16:19:43 msg="No change" load=300 current=9 wanted=3 target=9 reason=stabilizing
16:20:01 msg=Scaled      load=300 current=9 wanted=3 target=7 reason=rate-limited
16:20:07 msg=Scaled      load=300 current=7 wanted=3 target=5 reason=rate-limited
16:20:13 msg=Scaled      load=300 current=5 wanted=3 target=3 reason=follows-load
```

It goes up at once. The first step down comes 20 seconds after the last poll that saw the high load, and the rest follow in steps. After that the test stops Prometheus for 40 seconds, and the count stays where it is.

## Don't use mine

This is a program for reading. For real work, use the HPA with a metrics adapter, or KEDA, which creates an HPA for you. They combine several metrics, can look at which pods are ready, and have been running in many clusters for years. All the rules above are in the HPA too, and its settings make more sense once you have seen what they prevent:

- `stabilizationWindowSeconds` under `behavior.scaleDown` is the scale-down window. The default is 300 seconds.
- `policies` under `behavior` are the rate limits.
- An `External` metric with an `AverageValue` target is the total load divided by a target per replica.

If your HPA flaps, look at the window first. And if it uses an average per pod, check what that average does while new pods start.

The code is at [hellosyed/metrics-autoscaler](https://github.com/hellosyed/metrics-autoscaler). The whole decision is in [one file](../internal/decide/decide.go), and `make simulate` gives you the numbers from this post.
