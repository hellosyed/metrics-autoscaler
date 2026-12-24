// Package prom reads one number from Prometheus, and refuses anything it can't trust.
package prom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrNoData means that the query worked and returned nothing. Either the metric is
// missing, or its newest sample is older than the maximum age.
var ErrNoData = errors.New("the query returned no data")

// maxBody is far more than an answer with one number needs.
const maxBody = 1 << 20

// Query is a PromQL query that returns a single number.
type Query struct {
	URL  string // base URL of Prometheus
	Expr string
	// MaxAge is how old a sample may be. Prometheus itself uses samples of up to
	// 5 minutes ago without saying so: the timestamp in its answer is the time of
	// the query, not of the sample.
	MaxAge time.Duration
	Client *http.Client
}

type response struct {
	Status    string   `json:"status"`
	ErrorType string   `json:"errorType"`
	Error     string   `json:"error"`
	Warnings  []string `json:"warnings"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

// Load runs the query.
func (q Query) Load(ctx context.Context) (float64, error) {
	form := url.Values{
		"query":          {q.Expr},
		"lookback_delta": {seconds(q.MaxAge)},
	}
	endpoint := strings.TrimSuffix(q.URL, "/") + "/api/v1/query"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	res, err := q.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return 0, fmt.Errorf("reading the answer: %w", err)
	}

	var r response
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, fmt.Errorf("prometheus answered %s, and not with JSON", res.Status)
	}
	if r.Status != "success" {
		return 0, fmt.Errorf("prometheus answered %s: %s: %s", res.Status, r.ErrorType, r.Error)
	}
	// A warning can mean that a part of the data is missing. The sum of the rest
	// looks like a drop in load.
	if len(r.Warnings) > 0 {
		return 0, fmt.Errorf("prometheus warns: %s", strings.Join(r.Warnings, "; "))
	}
	return number(r.Data.ResultType, r.Data.Result)
}

// number takes the value out of a scalar, or out of a vector with one series.
func number(resultType string, result json.RawMessage) (float64, error) {
	var point [2]any // a time and a value, such as [1767268800.123, "42"]
	switch resultType {
	case "scalar":
		if err := json.Unmarshal(result, &point); err != nil {
			return 0, fmt.Errorf("reading the scalar: %w", err)
		}
	case "vector":
		var series []struct {
			Value [2]any `json:"value"`
		}
		if err := json.Unmarshal(result, &series); err != nil {
			return 0, fmt.Errorf("reading the vector: %w", err)
		}
		switch len(series) {
		case 0:
			return 0, ErrNoData
		case 1:
			point = series[0].Value
		default:
			return 0, fmt.Errorf("the query returned %d series instead of one: add sum() around it", len(series))
		}
	default:
		return 0, fmt.Errorf("the query returned a %s instead of a single number", resultType)
	}

	text, ok := point[1].(string)
	if !ok {
		return 0, errors.New("the answer has no plain number in it")
	}
	return strconv.ParseFloat(text, 64)
}

func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}
