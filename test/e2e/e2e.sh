#!/usr/bin/env bash
# Scales a real Deployment up and down with a made-up load. Needs the cluster from
# `make up`. CONTEXT and KUBECONFIG come from the Makefile.
set -euo pipefail

NAMESPACE=demo
k() { kubectl --context "$CONTEXT" --namespace "$NAMESPACE" "$@"; }

STARTED=$SECONDS
say() { printf '\n[%3ds] %s\n' "$((SECONDS - STARTED))" "$*"; }
pass() { echo "  ok: $*"; }
fail() {
  echo "  FAILED: $*" >&2
  exit 1
}

wait_for() { # <seconds> <what> <command...>
  local deadline=$((SECONDS + $1)) what=$2
  shift 2
  until "$@"; do
    ((SECONDS < deadline)) || fail "waited too long: $what"
    sleep 1
  done
  pass "$what"
}

load() { k get --raw "/api/v1/namespaces/$NAMESPACE/services/loadsource:8080/proxy/set?$1" | sed 's/^/  load source: /'; }
query() { # <PromQL> [more parameters]
  k get --raw "/api/v1/namespaces/$NAMESPACE/services/prometheus:9090/proxy/api/v1/query?query=$1${2:-}" | jq -r '.data.result[0].value[1] // "no data"'
}
replicas() { k get deployment web -o jsonpath='{.spec.replicas}'; }
replicas_are() { [ "$(replicas)" = "$1" ]; }
autoscaler_log() { k logs deployment/metrics-autoscaler --timestamps=false; }
last_reason_is() { autoscaler_log | tail -1 | grep -q "reason=$1"; }
# The steps since the given line of the log, such as "2>4 4>6".
steps_since() {
  autoscaler_log | tail -n "+$1" | sed -n 's/.*msg=Scaled .*current=\([0-9]*\) .*target=\([0-9]*\) .*/\1>\2/p' | paste -sd ' ' -
}
next_line() { echo $(($(autoscaler_log | wc -l) + 1)); }
stays_at() { # <replicas> <seconds>
  local deadline=$((SECONDS + $2))
  while ((SECONDS < deadline)); do
    replicas_are "$1" || fail "the count is $(replicas), and should have stayed at $1"
    sleep 1
  done
  pass "still $1 replicas after $2 seconds"
}
steps_are() { # <line> <steps>
  local steps
  steps=$(steps_since "$1")
  [ "$steps" = "$2" ] || fail "the steps were $steps, and should have been $2"
  pass "the steps were $steps"
}

say "The service account can scale web, and nothing else"
can() { # <yes|no> <arguments of can-i>
  local want=$1 got
  shift
  got=$(k auth can-i "$@" --as "system:serviceaccount:$NAMESPACE:metrics-autoscaler" 2>/dev/null || true)
  [ "$got" = "$want" ] || fail "can-i $*: $got, and should be $want"
  pass "can-i $*: $got"
}
can yes get deployments.apps/web --subresource=scale
can yes update deployments.apps/web --subresource=scale
can no patch deployments.apps/web --subresource=scale
can no update deployments.apps/loadsource --subresource=scale
can no get deployments.apps/web
can no update deployments.apps/web
can no list pods
can no get secrets

say "A dry run decides, but changes nothing"
load load=900
would_scale() { autoscaler_log | grep "Would scale" | grep -q "current=2 wanted=9 target=4"; }
wait_for 30 "it would scale from 2 to 4 on the way to 9" would_scale
stays_at 2 5
load load=200
wait_for 30 "the load is back to normal" last_reason_is within-tolerance

say "The load goes up: it follows at once, 2 replicas at a time"
k patch deployment metrics-autoscaler --type json \
  -p '[{"op": "add", "path": "/spec/template/spec/containers/0/args/-", "value": "-dry-run=false"}]' >/dev/null
k rollout status deployment/metrics-autoscaler --timeout 60s >/dev/null
wait_for 30 "2 replicas are right for a load of 200" last_reason_is within-tolerance
load load=900
wait_for 60 "9 replicas" replicas_are 9
steps_are 1 "2>4 4>6 6>8 8>9"
k rollout status deployment/web --timeout 60s >/dev/null
pass "all 9 pods run"

say "The load goes down: it waits for the window, then takes 2 replicas at a time"
line=$(next_line)
load load=300
dropped=$SECONDS
wait_for 20 "the scale-down window holds it" last_reason_is stabilizing
wait_for 45 "it starts to scale down" replicas_are 7
waited=$((SECONDS - dropped))
((waited >= 18)) || fail "it waited only $waited seconds, and the window is 20"
pass "it waited $waited seconds"
wait_for 30 "3 replicas" replicas_are 3
steps_are "$line" "9>7 7>5 5>3"

say "The metric is stale: it holds, although Prometheus still has the old number"
load frozen=true
wait_for 30 "the load is unknown" last_reason_is no-metric
old=$(query 'sum(demo_load)')
fresh=$(query 'sum(demo_load)' '&lookback_delta=10')
[ "$old" = 300 ] || fail "a plain query should still give 300, not $old"
[ "$fresh" = "no data" ] || fail "a query with a maximum age should give no data, not $fresh"
pass "a plain query gives $old, one with a maximum age gives $fresh"
k scale deployment web --replicas 6 >/dev/null # 300 would mean 3 replicas
stays_at 6 25

say "Prometheus is down: it holds, and isn't restarted"
load "frozen=false&load=200"
k scale deployment prometheus --replicas 0 >/dev/null
k wait --for=delete pod -l app=prometheus --timeout 60s >/dev/null
line=$(next_line)
before=$(replicas)
stays_at "$before" 40
autoscaler_log | tail -n "+$line" | grep "msg=\"No change\"" | grep -v "reason=no-metric" && fail "it decided something without a metric"
restarts=$(k get pods -l app=metrics-autoscaler -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}')
[ "$restarts" = 0 ] || fail "the autoscaler restarted $restarts times"
pass "the autoscaler didn't restart"

say "Prometheus is back: it waits for a full window, then goes to the minimum"
line=$(next_line)
k scale deployment prometheus --replicas 1 >/dev/null
k rollout status deployment/prometheus --timeout 60s >/dev/null
wait_for 30 "the scale-down window holds it" last_reason_is stabilizing
wait_for 60 "2 replicas" replicas_are 2
steps_are "$line" "6>4 4>2"

say "Its own metrics tell the story"
metrics=$(k get --raw "/api/v1/namespaces/$NAMESPACE/pods/$(k get pods -l app=metrics-autoscaler -o jsonpath='{.items[0].metadata.name}'):8080/proxy/metrics")
metric() { grep -F "$1 " <<<"$metrics" | awk '{print $2}'; }
grep '^autoscaler_' <<<"$metrics" | sed 's/^/  /'
[ "$(metric 'autoscaler_scales_total{direction="up"}')" = 4 ] || fail "it should count 4 scale-ups"
[ "$(metric 'autoscaler_scales_total{direction="down"}')" = 5 ] || fail "it should count 5 scale-downs"
(($(metric 'autoscaler_errors_total{source="prometheus"}') > 0)) || fail "it should count failed queries"
pass "they match what happened"

say "All passed"
