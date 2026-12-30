package fetcher

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchSpire2GrowJobs(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("WorkspaceId") != "ACME-1" {
			http.Error(w, "no workspace", http.StatusBadRequest)
			return
		}
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		switch page {
		case "1":
			fmt.Fprint(w, `{"total":3,"entities":[
				{"id":"r1","displayId":"J-1","jobTitle":" Backend Engineer ","requiredExperienceInMonths":{"from":96,"to":140},
				 "jobLocation":[{"fqLocationName":"Bengaluru, Karnataka, India"},{"city":"Mumbai","country":"India"}]},
				{"id":7,"jobTitle":"Designer"}]}`)
		case "2":
			fmt.Fprint(w, `{"total":3,"entities":[{"displayId":"J-3","jobTitle":"Analyst","requiredExperienceInMonths":{"from":0,"to":24}}]}`)
		default:
			t.Errorf("unexpected page %s", page)
		}
	}))
	defer srv.Close()
	old := spire2growAPIBase
	spire2growAPIBase = srv.URL
	spire2growJobSites["ACME-1"] = "https://jobs.acme.test"
	defer func() { spire2growAPIBase = old; delete(spire2growJobSites, "ACME-1") }()

	jobs, err := FetchJobs(context.Background(), "https://careers.acme.test", PlatformSpire2Grow, "ACME-1", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 || len(pages) != 2 {
		t.Fatalf("got %d jobs from pages %v, want 3 from pages 1 and 2", len(jobs), pages)
	}
	want := []Job{
		{ID: "r1", Title: "Backend Engineer", Location: "Bengaluru, Karnataka, India; Mumbai, India", URL: "https://jobs.acme.test/jobs/J-1", Experience: "8-12 years"},
		{ID: "7", Title: "Designer", URL: "https://careers.acme.test"},
		{ID: "J-3", Title: "Analyst", URL: "https://jobs.acme.test/jobs/J-3", Experience: "0-2 years"},
	}
	for i, w := range want {
		g := jobs[i]
		if g.ID != w.ID || g.Title != w.Title || g.Location != w.Location || g.URL != w.URL || g.Experience != w.Experience {
			t.Errorf("job %d = %+v, want %+v", i, g, w)
		}
	}

	// 8-12 years matches someone asking for up to 10; 0-2 doesn't match a 5+ filter.
	if got := FilterJobs(jobs, nil, nil, intPtr(5), nil); len(got) != 2 {
		t.Errorf("min 5 years kept %d jobs, want 2 (Designer has no range so it stays)", len(got))
	}

	if p, b := DetectPlatform("https://jobs.myntra.com/home"); p != PlatformSpire2Grow || spire2growJobSites[b] != "https://jobs.myntra.com" {
		t.Errorf("DetectPlatform(myntra) = %q, %q", p, b)
	}
}
