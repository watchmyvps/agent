package sender

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSendRetriesServerErrorsButNotUnauthorized(t *testing.T) {
	retryDelays = []time.Duration{0, time.Millisecond, time.Millisecond}

	var calls atomic.Int32
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer wmv_test" || r.URL.Path != "/v1/ingest" {
			t.Errorf("request inesperado: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer flaky.Close()
	if err := New(flaky.URL, "wmv_test", "test").Send(context.Background(), map[string]int{"v": 1}); err != nil || calls.Load() != 3 {
		t.Fatalf("debió reintentar hasta lograrlo: err=%v calls=%d", err, calls.Load())
	}

	calls.Store(0)
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	err := New(unauthorized.URL, "wmv_test", "test").Send(context.Background(), map[string]int{"v": 1})
	var responseErr *ResponseError
	if !errors.As(err, &responseErr) || responseErr.Status != 401 || calls.Load() != 1 {
		t.Fatalf("401 no se reintenta: err=%v calls=%d", err, calls.Load())
	}
}
