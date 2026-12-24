package main

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

var required = []string{"-deployment=web", "-prometheus-url=http://prometheus:9090", "-query=sum(x)", "-target-per-replica=100"}

func TestDefaults(t *testing.T) {
	o, err := parse(required, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c := o.scaling; c.Min != 1 || c.Max != 10 || c.ScaleDownWindow != 5*time.Minute || c.Up.Replicas != 4 || c.Down.Percent != 10 {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"bounds", []string{"-min=3", "-max=30"}, ""},
		{"no window", []string{"-scale-down-window=0"}, ""},
		{"window shorter than a slow poll", []string{"-scale-down-window=30s"}, "slowest poll, 30s"},
		{"not a number", []string{"-min=few"}, "invalid value"},
		{"too large", []string{"-max=3000000000"}, "out of range"},
		{"scale to zero", []string{"-min=0"}, "minimum"},
		{"no interval", []string{"-interval=0"}, "above 0"},
		{"stray argument", []string{"web"}, "unexpected argument"},
		{"empty query", []string{"-query="}, "-query is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(slices.Concat(required, tt.args), io.Discard)
			if tt.wantErr == "" {
				if err != nil {
					t.Error(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("got %v, want an error with %q", err, tt.wantErr)
			}
		})
	}
}
