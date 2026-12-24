package sim

import (
	"os"
	"path/filepath"
	"testing"
)

// The numbers in the docs must be the ones that the code gives now.
func TestDocsAreUpToDate(t *testing.T) {
	for name, want := range Report() {
		got, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("docs/%s is out of date: run make simulate", name)
		}
	}
}

// The window has to help with every load, not only with the one in the chart.
func TestWindowStopsFlapping(t *testing.T) {
	cases := Cases()
	tolerance, window := cases[2], cases[3]
	for seed := range uint64(50) {
		load := Load(seed)
		without, with := Run(load, tolerance.New()), Run(load, window.New())
		if with.Turns*2 > without.Turns {
			t.Errorf("seed %d: %d turns with the window, %d without: want at most half", seed, with.Turns, without.Turns)
		}
	}
}

func TestSteadyLoadSettles(t *testing.T) {
	load := make([]float64, 1200)
	for i := range load {
		load[i] = 1000
	}
	for _, c := range Cases()[1:] {
		r := Run(load, c.New())
		if last := r.Replicas[len(r.Replicas)-1]; last != 10 || r.Turns != 0 {
			t.Errorf("%s: ended with %d replicas after %d turns, want 10 after 0", c.Name, last, r.Turns)
		}
	}
}
