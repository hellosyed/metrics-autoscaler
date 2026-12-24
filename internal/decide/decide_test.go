package decide

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

// base has no window and no limits, so that each test can add the rule it is about.
var base = Config{TargetPerReplica: 100, Min: 2, Max: 20, Tolerance: 0.1}

func with(change func(*Config)) Config {
	c := base
	change(&c)
	return c
}

func TestOneDecision(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		current int32
		load    float64
		wanted  int32
		target  int32
		reason  Reason
	}{
		{"load doubles", base, 5, 1000, 10, 10, FollowsLoad},
		{"load halves", base, 10, 500, 5, 5, FollowsLoad},
		{"part of a replica rounds up", base, 5, 701, 8, 8, FollowsLoad},
		{"exactly on target", base, 5, 500, 5, 5, WithinTolerance},
		{"just inside the tolerance, above", base, 10, 1099, 10, 10, WithinTolerance},
		{"just inside the tolerance, below", base, 10, 901, 10, 10, WithinTolerance},
		{"just outside the tolerance, above", base, 10, 1101, 12, 12, FollowsLoad},
		{"just outside the tolerance, below", base, 10, 899, 9, 9, FollowsLoad},
		{"no tolerance", with(func(c *Config) { c.Tolerance = 0 }), 10, 1001, 11, 11, FollowsLoad},
		{"more than the maximum", base, 10, 5000, 20, 20, AtBound},
		{"at the maximum already", base, 20, 5000, 20, 20, AtBound},
		{"less than the minimum", base, 5, 10, 2, 2, AtBound},
		{"zero load is a real value", base, 5, 0, 2, 2, AtBound},
		{"a load that overflows an int32", base, 5, 1e300, 20, 20, AtBound},
		{"a rounding error adds no replica", with(func(c *Config) { c.TargetPerReplica = 0.1; c.Tolerance = 0 }), 2, 0.1 + 0.2, 3, 3, FollowsLoad},
		{"turned off", base, 0, 1000, 0, 0, Paused},
		{"above the maximum", base, 30, 3000, 20, 20, OutOfBounds},
		{"below the minimum", base, 1, 100, 2, 2, OutOfBounds},
		{"NaN", base, 5, math.NaN(), 5, 5, NoMetric},
		{"infinite", base, 5, math.Inf(1), 5, 5, NoMetric},
		{"negative", base, 5, -1, 5, 5, NoMetric},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := Decide(tt.cfg, State{}, Input{Now: t0, Current: tt.current, Load: tt.load, LoadKnown: true})
			want := Decision{Current: tt.current, Wanted: tt.wanted, Target: tt.target, Reason: tt.reason}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

// step is one call to Decide. The replica count carries over from step to step.
type step struct {
	at     time.Duration
	load   float64 // below 0 means unknown
	target int32
	reason Reason
}

const unknown = -1

func TestSequences(t *testing.T) {
	window := with(func(c *Config) { c.ScaleDownWindow = time.Minute })
	limits := with(func(c *Config) {
		c.Up = Limit{Replicas: 4, Percent: 100, Period: time.Minute}
		c.Down = Limit{Percent: 10, Period: time.Minute}
	})
	sec := time.Second

	tests := []struct {
		name  string
		cfg   Config
		start int32
		steps []step
	}{
		{"scaling down waits for the window, scaling up doesn't", window, 5, []step{
			{0, 1000, 10, FollowsLoad},
			{15 * sec, 500, 10, Stabilizing},
			{59 * sec, 500, 10, Stabilizing},
			{60 * sec, 500, 5, FollowsLoad},
			{75 * sec, 1000, 10, FollowsLoad},
		}},
		{"a short dip changes nothing", window, 10, []step{
			{0, 1000, 10, WithinTolerance},
			{15 * sec, 300, 10, Stabilizing},
			{30 * sec, 1000, 10, WithinTolerance},
			{75 * sec, 300, 10, Stabilizing},
			{90 * sec, 300, 3, FollowsLoad},
		}},
		{"it goes down to the highest count in the window", window, 10, []step{
			{0, 1000, 10, WithinTolerance},
			{30 * sec, 700, 10, Stabilizing},
			{60 * sec, 300, 7, Stabilizing},
			{90 * sec, 300, 3, FollowsLoad},
		}},
		{"a restart waits a full window", window, 10, []step{
			{0, 300, 10, Stabilizing},
			{45 * sec, 300, 10, Stabilizing},
			{60 * sec, 300, 3, FollowsLoad},
		}},
		{"a metric that comes back waits a full window", window, 10, []step{
			{0, 1000, 10, WithinTolerance},
			{30 * sec, unknown, 10, NoMetric},
			{120 * sec, unknown, 10, NoMetric},
			{150 * sec, 300, 10, Stabilizing},
			{180 * sec, 300, 3, FollowsLoad},
		}},
		{"a long gap between calls is like a restart", window, 10, []step{
			{0, 300, 10, Stabilizing},
			{600 * sec, 300, 10, Stabilizing},
			{630 * sec, 300, 10, Stabilizing},
			{660 * sec, 300, 3, FollowsLoad},
		}},
		{"a missing metric doesn't stop it from scaling up later", window, 5, []step{
			{0, unknown, 5, NoMetric},
			{15 * sec, 1000, 10, FollowsLoad},
		}},
		{"scaling up is limited per period, not per call", limits, 2, []step{
			{0, 2000, 6, RateLimited},        // 4 replicas, which is more than 100%
			{15 * sec, 2000, 6, RateLimited}, // nothing left in this minute
			{59 * sec, 2000, 6, RateLimited},
			{60 * sec, 2000, 12, RateLimited}, // 100%, which is now more than 4
			{120 * sec, 2000, 20, FollowsLoad},
		}},
		{"scaling down in small steps never gets stuck", limits, 5, []step{
			{0, 200, 4, RateLimited}, // 10% of 5 rounds up to 1
			{30 * sec, 200, 4, RateLimited},
			{60 * sec, 200, 3, RateLimited},
			{120 * sec, 200, 2, FollowsLoad},
		}},
		{"going back to the count at the start of the period is allowed", limits, 2, []step{
			{0, 600, 6, FollowsLoad},
			{15 * sec, 200, 2, FollowsLoad},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var state State
			current := tt.start
			for _, s := range tt.steps {
				now := t0.Add(s.at)
				var d Decision
				d, state = Decide(tt.cfg, state, Input{Now: now, Current: current, Load: s.load, LoadKnown: s.load != unknown})
				if d.Target != s.target || d.Reason != s.reason {
					t.Fatalf("at %s: got %d (%s), want %d (%s)", s.at, d.Target, d.Reason, s.target, s.reason)
				}
				if d.Target != current {
					state = state.Scaled(now, current, d.Target)
				}
				current = d.Target
			}
		})
	}
}

// A decision must stay between the bounds, and move only toward what the load asks
// for, whatever happened before.
func TestInvariants(t *testing.T) {
	cfg := Config{
		TargetPerReplica: 100, Min: 2, Max: 50, Tolerance: 0.1, ScaleDownWindow: 2 * time.Minute,
		Up:   Limit{Replicas: 4, Percent: 100, Period: 30 * time.Second},
		Down: Limit{Replicas: 1, Percent: 10, Period: time.Minute},
	}
	for seed := range uint64(200) {
		random := rand.New(rand.NewPCG(seed, 0))
		var state State
		current := int32(2 + random.IntN(49))
		now := t0
		for range 300 {
			now = now.Add(time.Duration(1+random.IntN(40)) * time.Second)
			in := Input{Now: now, Current: current, Load: random.Float64() * 6000, LoadKnown: random.IntN(10) > 0}
			var d Decision
			d, state = Decide(cfg, state, in)

			if d.Target < cfg.Min || d.Target > cfg.Max {
				t.Fatalf("seed %d: %+v is out of bounds", seed, d)
			}
			if d.Target < min(d.Current, d.Wanted) || d.Target > max(d.Current, d.Wanted) {
				t.Fatalf("seed %d: %+v moves away from what is wanted", seed, d)
			}
			if !in.LoadKnown && d.Target != d.Current {
				t.Fatalf("seed %d: %+v scales without knowing the load", seed, d)
			}
			// One update in five fails, and then the count stays as it was.
			if d.Target != current && random.IntN(5) > 0 {
				state = state.Scaled(now, current, d.Target)
				current = d.Target
			}
		}
	}
}

func TestDecideLeavesItsInputAlone(t *testing.T) {
	cfg := with(func(c *Config) { c.ScaleDownWindow = time.Minute })
	_, before := Decide(cfg, State{}, Input{Now: t0, Current: 10, Load: 300, LoadKnown: true})
	in := Input{Now: t0.Add(15 * time.Second), Current: 10, Load: 500, LoadKnown: true}

	first, _ := Decide(cfg, before, in)
	Decide(cfg, before, Input{Now: in.Now, Current: 10, Load: 2000, LoadKnown: true})
	if again, _ := Decide(cfg, before, in); again != first {
		t.Errorf("the same input gave %+v and then %+v", first, again)
	}
}

func TestValidate(t *testing.T) {
	if err := base.Validate(); err != nil {
		t.Errorf("a good config is refused: %v", err)
	}
	for name, change := range map[string]func(*Config){
		"no target":              func(c *Config) { c.TargetPerReplica = 0 },
		"NaN target":             func(c *Config) { c.TargetPerReplica = math.NaN() },
		"infinite target":        func(c *Config) { c.TargetPerReplica = math.Inf(1) },
		"minimum of 0":           func(c *Config) { c.Min = 0 },
		"maximum below minimum":  func(c *Config) { c.Max = 1 },
		"negative tolerance":     func(c *Config) { c.Tolerance = -0.1 },
		"tolerance of 100%":      func(c *Config) { c.Tolerance = 1 },
		"negative window":        func(c *Config) { c.ScaleDownWindow = -1 },
		"negative limit":         func(c *Config) { c.Up = Limit{Replicas: -1, Period: 1} },
		"limit without a period": func(c *Config) { c.Down = Limit{Percent: 10} },
	} {
		if with(change).Validate() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
