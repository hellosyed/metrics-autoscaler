package prom

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	vector := func(series string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + series + `]}}`
	}
	tests := []struct {
		name    string
		status  int
		body    string
		want    float64
		wantErr string // empty if it should work
	}{
		{"one series", 200, vector(`{"metric":{},"value":[1767268800.1,"42.5"]}`), 42.5, ""},
		{"a scalar", 200, `{"status":"success","data":{"resultType":"scalar","result":[1767268800,"7"]}}`, 7, ""},
		{"zero is a number", 200, vector(`{"metric":{},"value":[1767268800,"0"]}`), 0, ""},
		{"no data", 200, vector(``), 0, "no data"},
		{"two series", 200, vector(`{"value":[1,"1"]},{"value":[1,"2"]}`), 0, "2 series"},
		{"a histogram", 200, vector(`{"metric":{},"histogram":[1767268800,{"count":"3"}]}`), 0, "no plain number"},
		{"a range", 200, `{"status":"success","data":{"resultType":"matrix","result":[]}}`, 0, "a matrix"},
		{"part of the data is missing", 200, `{"status":"success","warnings":["remote read failed"],"data":{"resultType":"vector","result":[{"value":[1,"1"]}]}}`, 0, "remote read failed"},
		{"a bad query", 400, `{"status":"error","errorType":"bad_data","error":"parse error"}`, 0, "bad_data: parse error"},
		{"a proxy in the way", 502, `<html>Bad gateway</html>`, 0, "502 Bad Gateway"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/api/v1/query" || r.FormValue("query") != "sum(up)" || r.FormValue("lookback_delta") != "90" {
					t.Errorf("unexpected request: %s %v", r.URL.Path, r.Form)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			q := Query{URL: server.URL + "/prefix/", Expr: "sum(up)", MaxAge: 90 * time.Second, Client: server.Client()}
			got, err := q.Load(t.Context())
			switch {
			case tt.wantErr == "" && (err != nil || got != tt.want):
				t.Errorf("got %v, %v, want %v", got, err, tt.want)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got error %v, want one with %q", err, tt.wantErr)
			}
			if tt.name == "no data" && !errors.Is(err, ErrNoData) {
				t.Errorf("got %v, want ErrNoData", err)
			}
		})
	}
}

func TestLoadWhenPrometheusIsDown(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if _, err := (Query{URL: server.URL, Expr: "up", Client: http.DefaultClient}).Load(t.Context()); err == nil {
		t.Error("want an error")
	}
}
