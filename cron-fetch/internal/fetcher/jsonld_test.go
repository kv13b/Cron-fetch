package fetcher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

const jsonLDPage = `<html><head>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Backend Engineer &amp; SRE",
 "url":"/jobs/1","identifier":{"@type":"PropertyValue","name":"Acme","value":"R-100"},
 "jobLocation":{"@type":"Place","address":{"addressLocality":"Mangaluru","addressRegion":"Karnataka","addressCountry":{"name":"India"}}}}</script>
<script type="application/ld+json">not json</script>
<script type="application/ld+json">{"@graph":[{"@type":"Organization","name":"Acme"},
 {"@type":["JobPosting"],"title":"Designer","url":"https://acme.test/jobs/2","jobLocationType":"TELECOMMUTE"}]}</script>
<script type="application/ld+json">{"@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":"JobPosting","title":"Designer","url":"https://acme.test/jobs/2"}}]}</script>
</head></html>`

func TestParseJSONLDJobs(t *testing.T) {
	got := parseJSONLDJobs(jsonLDPage, "https://acme.test/careers")
	want := []Job{
		{ID: "R-100", Title: "Backend Engineer & SRE", Location: "Mangaluru, Karnataka, India", URL: "https://acme.test/jobs/1"},
		{ID: "https://acme.test/jobs/2", Title: "Designer", Location: "Remote", URL: "https://acme.test/jobs/2"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d jobs %+v, want %d (broken block skipped, duplicate dropped)", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("job %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if jobs := parseJSONLDJobs("<html><body>no data</body></html>", "https://acme.test"); len(jobs) != 0 {
		t.Errorf("page without JSON-LD gave %+v", jobs)
	}
}

func TestFetchJobs_FallsBackToJSONLD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/careers" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(jsonLDPage))
	}))
	defer srv.Close()

	jobs, err := FetchJobs(context.Background(), srv.URL+"/careers", "", "", 1)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("FetchJobs() = %d jobs, %v; want 2 from JSON-LD", len(jobs), err)
	}

	// Without JobPosting data the unsupported error still comes back.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/careers" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("<html>hi</html>"))
	}))
	defer plain.Close()
	if _, err := FetchJobs(context.Background(), plain.URL+"/careers", "", "", 1); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Errorf("error = %v, want ErrUnsupportedPlatform", err)
	}
}
