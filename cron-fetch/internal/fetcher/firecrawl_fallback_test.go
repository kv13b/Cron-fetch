package fetcher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fcFallback serves a career page nothing else can read, plus a Firecrawl
// server that answers with status and body after release is closed (nil = at once).
func fcFallback(t *testing.T, status int, body string, interval time.Duration, release chan struct{}) (careerURL string, calls *atomic.Int32) {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html><body>Careers</body></html>"))
	}))
	t.Cleanup(site.Close)
	calls = new(atomic.Int32)
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if release != nil {
			<-release
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(fc.Close)
	SetFirecrawl(fcKey, fc.URL, interval)
	t.Cleanup(func() { SetFirecrawl("", "", 0) })
	return site.URL + "/careers", calls
}

const fcOneJob = `{"success":true,"data":{"json":{"jobs":[{"title":"Engineer","url":"/jobs/1"}]}}}`

func TestFetchJobs_FirecrawlOncePerInterval(t *testing.T) {
	url, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	for _, u := range []string{url, url, url + "/"} {
		jobs, err := FetchJobs(context.Background(), u, "", "", 1)
		if err != nil || len(jobs) != 1 || !FromFirecrawl(jobs) {
			t.Fatalf("jobs=%+v err=%v", jobs, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("firecrawl calls = %d, want 1", n)
	}
}

// memStore is a FirecrawlStore that outlives SetFirecrawl, as the database outlives a restart.
type memStore struct {
	jobs   []Job
	readAt time.Time
}

func (m *memStore) Load(context.Context, string) ([]Job, time.Time, error) {
	return m.jobs, m.readAt, nil
}

func (m *memStore) Save(_ context.Context, _ string, jobs []Job) error {
	m.jobs, m.readAt = jobs, time.Now()
	return nil
}

func TestFirecrawlStore(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		status     int
		wantJobs   int
		wantCalls  int32
	}{
		{"jobs are kept", fcOneJob, 200, 1, 1},
		{"no jobs is kept", fcWrap(`[]`), 200, 0, 1},
		{"other failures are not", `{"error":"payment required"}`, 402, 0, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url, calls := fcFallback(t, tt.status, tt.body, time.Hour, nil)
			store := &memStore{}
			SetFirecrawlStore(store)
			t.Cleanup(func() { SetFirecrawlStore(nil) })
			read := func() {
				t.Helper()
				jobs, err := firecrawlJobs(context.Background(), url)
				if len(jobs) != tt.wantJobs || (err == nil) != (tt.wantJobs > 0) {
					t.Fatalf("jobs=%+v err=%v", jobs, err)
				}
				SetFirecrawl(fcKey, firecrawl.base, time.Hour) // as a restart: forgets reads in memory
			}
			read()
			read()
			if n := calls.Load(); n != tt.wantCalls {
				t.Errorf("firecrawl calls = %d, want %d", n, tt.wantCalls)
			}

			store.readAt = time.Now().Add(-2 * time.Hour)
			read()
			if n := calls.Load(); n != tt.wantCalls+1 {
				t.Errorf("after the interval: firecrawl calls = %d, want %d", n, tt.wantCalls+1)
			}
		})
	}
}

func TestFetchJobs_FirecrawlReadsAgainAfterInterval(t *testing.T) {
	url, calls := fcFallback(t, 200, fcOneJob, time.Nanosecond, nil)
	for range 2 {
		if _, err := FetchJobs(context.Background(), url, "", "", 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("firecrawl calls = %d, want 2", n)
	}
}

func TestFetchJobs_FirecrawlFailureStaysUnsupported(t *testing.T) {
	url, calls := fcFallback(t, 402, `{"error":"payment required"}`, time.Hour, nil)
	for range 2 {
		if _, err := FetchJobs(context.Background(), url, "", "", 1); !errors.Is(err, ErrUnsupportedPlatform) {
			t.Fatalf("err = %v, want ErrUnsupportedPlatform", err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("firecrawl calls = %d, want 1 (failures are reused)", n)
	}
}

func TestFetchJobs_FirecrawlSkippedForSavedPlatform(t *testing.T) {
	url, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	if _, err := FetchJobs(context.Background(), url, PlatformTalentBrew, "", 1); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Errorf("err = %v, want ErrUnsupportedPlatform", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("firecrawl calls = %d, want 0", n)
	}
}

func TestFetchJobs_FirecrawlForBlockedSite(t *testing.T) {
	_, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer blocked.Close()
	jobs, err := FetchJobs(context.Background(), blocked.URL, "", "", 1)
	if err != nil || len(jobs) != 1 || calls.Load() != 1 {
		t.Errorf("jobs=%+v err=%v calls=%d", jobs, err, calls.Load())
	}
}

func TestFetchJobs_BackgroundSkipsFirecrawl(t *testing.T) {
	url, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	if _, err := FetchJobs(Background(context.Background()), url, "", "", 1); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Errorf("err = %v, want ErrUnsupportedPlatform", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("firecrawl calls = %d, want 0", n)
	}
}

func TestFirecrawlJobs_ReadSurvivesCallerTimeout(t *testing.T) {
	release := make(chan struct{})
	url, calls := fcFallback(t, 200, fcOneJob, time.Hour, release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := firecrawlJobs(ctx, url)
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}

	jobs, err := firecrawlJobs(context.Background(), url)
	if err != nil || len(jobs) != 1 || calls.Load() != 1 {
		t.Errorf("jobs=%+v err=%v calls=%d, want the first read reused", jobs, err, calls.Load())
	}
}
