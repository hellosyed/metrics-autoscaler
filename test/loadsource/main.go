// Command loadsource is a metric that the end-to-end test can set.
//
// /set?load=900 changes the load. /set?frozen=true keeps the timestamp from moving, so
// that Prometheus holds on to an old sample.
package main

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type source struct {
	mu       sync.Mutex
	load     float64
	frozenAt time.Time
}

func (s *source) set(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if text := r.FormValue("load"); text != "" {
		load, err := strconv.ParseFloat(text, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.load = load
	}
	switch r.FormValue("frozen") {
	case "true":
		s.frozenAt = time.Now()
	case "false":
		s.frozenAt = time.Time{}
	}
	fmt.Fprintf(w, "load=%v frozen=%v\n", s.load, !s.frozenAt.IsZero())
}

// metrics splits the load over two series, so that the query needs its sum().
func (s *source) metrics(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.frozenAt
	if at.IsZero() {
		at = time.Now()
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintln(w, "# TYPE demo_load gauge")
	for _, zone := range []string{"a", "b"} {
		fmt.Fprintf(w, "demo_load{zone=%q} %v %d\n", zone, s.load/2, at.UnixMilli())
	}
}

func main() {
	s := &source{load: 200}
	http.HandleFunc("GET /set", s.set)
	http.HandleFunc("GET /metrics", s.metrics)
	server := &http.Server{Addr: ":8080", ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
