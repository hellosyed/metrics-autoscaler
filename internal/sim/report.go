package sim

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	seed  = 1   // of the run in the chart and the first table
	seeds = 200 // for the second table
)

// Report returns the files that `make simulate` writes, by name.
func Report() map[string]string {
	load := Load(seed)
	var one, many strings.Builder
	cases := Cases()
	results := make([]Result, len(cases))
	for i, c := range cases {
		r := Run(load, c.New())
		results[i] = r
		row(&one, c.Name, r)

		all := make([]Result, seeds)
		for i := range all {
			all[i] = Run(Load(uint64(i+1)), c.New())
		}
		row(&many, c.Name, median(all))
	}

	const header = "| Autoscaler | Changes | Turns | Pods started | Replica-minutes | Overloaded |\n| --- | ---: | ---: | ---: | ---: | ---: |\n"
	var md strings.Builder
	md.WriteString("# Simulation results\n\nWritten by `make simulate`. Don't edit it by hand: a test compares it with a new run.\n\n")
	md.WriteString("The load and the pods are simulated, the decisions come from [`decide.go`](../internal/decide/decide.go). The settings are in [`sim.go`](../internal/sim/sim.go).\n\n")
	fmt.Fprintf(&md, "## One run\n\nSeed %d, 45 simulated minutes.\n\n%s%s\n", seed, header, one.String())
	fmt.Fprintf(&md, "## %d runs\n\nThe median of each column, over seeds 1 to %d.\n\n%s%s\n", seeds, seeds, header, many.String())
	md.WriteString("**Turns** counts how often the replica count changed direction. **Overloaded** is the time with more load than the ready pods can carry.\n")

	return map[string]string{
		"simulation.md": md.String(),
		"flapping.svg": chart(load, []panel{
			{"Naive: load per pod", results[0]},
			{"Total load, with a 10% tolerance", results[2]},
			{"The same, with a 5 minute scale-down window", results[3]},
		}),
	}
}

func row(b *strings.Builder, name string, r Result) {
	fmt.Fprintf(b, "| %s | %d | %d | %d | %.0f | %d s |\n", name, r.Changes, r.Turns, r.Started, r.ReplicaMinutes, int(r.Overloaded.Seconds()))
}

func median(all []Result) Result {
	middle := func(value func(Result) float64) float64 {
		values := make([]float64, len(all))
		for i, r := range all {
			values[i] = value(r)
		}
		slices.Sort(values)
		return values[len(values)/2]
	}
	return Result{
		Changes:        int(middle(func(r Result) float64 { return float64(r.Changes) })),
		Turns:          int(middle(func(r Result) float64 { return float64(r.Turns) })),
		Started:        int(middle(func(r Result) float64 { return float64(r.Started) })),
		ReplicaMinutes: middle(func(r Result) float64 { return r.ReplicaMinutes }),
		Overloaded:     time.Duration(middle(func(r Result) float64 { return float64(r.Overloaded) })),
	}
}
