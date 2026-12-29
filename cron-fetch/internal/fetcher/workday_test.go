package fetcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseWorkdayURL(t *testing.T) {
	tests := []struct {
		url  string
		want workdaySite
		ok   bool
	}{
		{"https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite", workdaySite{"nvidia.wd5.myworkdayjobs.com", "nvidia", "NVIDIAExternalCareerSite"}, true},
		{"https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite/", workdaySite{"nvidia.wd5.myworkdayjobs.com", "nvidia", "NVIDIAExternalCareerSite"}, true},
		{"https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite/job/US-CA/Some-Job_JR1", workdaySite{"nvidia.wd5.myworkdayjobs.com", "nvidia", "NVIDIAExternalCareerSite"}, true},
		{"https://nvidia.wd5.myworkdayjobs.com/", workdaySite{}, false},
		{"https://example.com/NVIDIAExternalCareerSite", workdaySite{}, false},
		{"not a url", workdaySite{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got, ok := parseWorkdayURL(tt.url)
			if ok != tt.ok || got != tt.want {
				t.Errorf("parseWorkdayURL() = (%+v, %v), want (%+v, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestDetectPlatform_Workday(t *testing.T) {
	platform, board := DetectPlatform("https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite")
	if platform != PlatformWorkday || board != "" {
		t.Errorf("DetectPlatform() = (%q, %q), want (%q, \"\")", platform, board, PlatformWorkday)
	}
}

// The fake server mimics Workday's quirks: 45 jobs at 20 per page, the total
// only reported on the first page, and one listing repeated across a page
// boundary (as happens when a job is posted mid-scan).
func TestFetchWorkdayJobs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Limit  int `json:"limit"`
			Offset int `json:"offset"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if r.Method != http.MethodPost || req.Limit != workdayPageSize {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		total := 45
		type posting struct {
			Title         string   `json:"title"`
			ExternalPath  string   `json:"externalPath"`
			LocationsText string   `json:"locationsText"`
			BulletFields  []string `json:"bulletFields"`
		}
		var postings []posting
		for i := req.Offset; i < req.Offset+req.Limit && i < total; i++ {
			n := i
			if i == 20 { // repeat job 19 at the start of page two
				n = 19
			}
			postings = append(postings, posting{
				Title:         fmt.Sprintf(" Engineer %d ", n),
				ExternalPath:  fmt.Sprintf("/job/City/Engineer-%d_JR%d", n, n),
				LocationsText: "India, Bangalore",
				BulletFields:  []string{fmt.Sprintf("JR%d", n)},
			})
		}

		reported := 0
		if req.Offset == 0 {
			reported = total
		}
		json.NewEncoder(w).Encode(map[string]any{"total": reported, "jobPostings": postings})
	}))
	defer srv.Close()

	old := workdayAPIURL
	workdayAPIURL = func(workdaySite) string { return srv.URL }
	t.Cleanup(func() { workdayAPIURL = old })

	jobs, err := FetchWorkdayJobs(context.Background(), "https://acme.wd1.myworkdayjobs.com/en-US/Careers", 100)
	if err != nil {
		t.Fatalf("FetchWorkdayJobs() error = %v", err)
	}
	if len(jobs) != 44 { // 45 slots minus the one repeated listing
		t.Fatalf("got %d jobs, want 44", len(jobs))
	}
	first := jobs[0]
	if first.ID != "JR0" || first.Title != "Engineer 0" || first.Location != "India, Bangalore" ||
		first.URL != "https://acme.wd1.myworkdayjobs.com/Careers/job/City/Engineer-0_JR0" {
		t.Errorf("first job = %+v", first)
	}
	if jobs[43].ID != "JR44" {
		t.Errorf("last job ID = %s, want JR44 (page order not preserved)", jobs[43].ID)
	}

	capped, err := FetchWorkdayJobs(context.Background(), "https://acme.wd1.myworkdayjobs.com/Careers", 1)
	if err != nil || len(capped) != 20 {
		t.Errorf("maxPages=1 gave %d jobs, err %v; want 20", len(capped), err)
	}

	if _, err := FetchWorkdayJobs(context.Background(), "https://example.com/careers", 1); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Errorf("non-workday URL error = %v, want ErrUnsupportedPlatform", err)
	}
}

// The fake server blocks the third request, as Workday does after a burst.
func TestFetchWorkdayJobs_RateLimited(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests++; requests == 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var req struct{ Offset int }
		json.NewDecoder(r.Body).Decode(&req)
		fmt.Fprintf(w, `{"total":60,"jobPostings":[{"title":"A","externalPath":"/job/X/A_JR%d","bulletFields":["JR%d"]}]}`, req.Offset, req.Offset)
	}))
	defer srv.Close()
	oldURL, oldWait := workdayAPIURL, workdayWait
	workdayAPIURL, workdayWait = func(workdaySite) string { return srv.URL }, 0
	t.Cleanup(func() { workdayAPIURL, workdayWait = oldURL, oldWait })
	const link = "https://acme.wd1.myworkdayjobs.com/Careers"

	jobs, err := FetchJobs(context.Background(), link, PlatformWorkday, "", 100)
	var partial *PartialError
	if !errors.As(err, &partial) || len(jobs) != 2 || partial.Read != 2 {
		t.Errorf("jobs=%d err=%v, want 2 jobs and a PartialError", len(jobs), err)
	}

	requests = 0
	if jobs, err = FetchJobs(Background(context.Background()), link, PlatformWorkday, "", 100); err != nil || len(jobs) != 3 {
		t.Errorf("background: jobs=%d err=%v, want all 3", len(jobs), err)
	}

	requests = 2
	_, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	defer func() {
		if n := calls.Load(); n != 0 {
			t.Errorf("firecrawl calls = %d, want 0 for a rate limit", n)
		}
	}()
	if jobs, err = FetchJobs(context.Background(), link, "", "", 100); !errors.Is(err, ErrRateLimited) || errors.As(err, &partial) || len(jobs) != 0 {
		t.Errorf("blocked at once: jobs=%d err=%v, want ErrRateLimited", len(jobs), err)
	}
}

// The fake server's filters are shaped like the real ones: grouped as on
// Target's site, with "remote" separate from the places as on Thomson Reuters'.
func TestFetchWorkdayJobs_Locations(t *testing.T) {
	const facets = `[
		{"facetParameter":"jobFamily","values":[{"descriptor":"Bangalore Hub","id":"family","count":99}]},
		{"facetParameter":"Location_Country","values":[{"descriptor":"India","id":"in","count":4},{"descriptor":"United States","id":"us","count":9000}]},
		{"facetParameter":"remoteType","values":[{"descriptor":"Remote","id":"remote","count":1},{"descriptor":"On-Site","id":"onsite","count":9}]},
		{"facetParameter":"locationMainGroup","values":[
			{"facetParameter":"locationHierarchy1","values":[{"descriptor":"Headquarters","id":"hq","count":5}]},
			{"facetParameter":"locations","values":[
				{"descriptor":"9 Main St, Indianapolis,IN","id":"indy","count":50},
				{"descriptor":"Bangalore,India","id":"blr1","count":1},
				{"descriptor":"Manyata Park, Bengaluru 540065","id":"blr2","count":1}]}]}]`
	job := func(n int, location string) string {
		return fmt.Sprintf(`{"title":"Job %d","externalPath":"/job/X/J_JR%d","locationsText":%q,"bulletFields":["JR%d"]}`, n, n, location, n)
	}
	lists := map[string]string{ // by the filter asked for
		`{}`:                            job(1, "Texas"),
		`{"locations":["blr1","blr2"]}`: job(2, "Bangalore,India") + "," + job(3, "2 Locations"),
		`{"locations":["blr1"]}`:        job(2, "Bangalore,India"),
		`{"remoteType":["remote"]}`:     job(3, "2 Locations") + "," + job(4, "Ohio"),
		`{"Location_Country":["in"]}`:   job(5, "Pune"),
	}
	requests, withFacets := 0, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req struct{ AppliedFacets json.RawMessage }
		json.NewDecoder(r.Body).Decode(&req)
		list, ok := lists[string(req.AppliedFacets)]
		if !ok {
			t.Errorf("unexpected filter %s", req.AppliedFacets)
		}
		sent := facets
		if !withFacets {
			sent = `[]`
		}
		fmt.Fprintf(w, `{"total":2,"jobPostings":[%s],"facets":%s}`, list, sent)
	}))
	defer srv.Close()
	old := workdayAPIURL
	workdayAPIURL = func(workdaySite) string { return srv.URL }
	t.Cleanup(func() { workdayAPIURL = old })

	check := func(locations []string, want string, wantRequests int) {
		t.Helper()
		requests = 0
		jobs, err := FetchJobs(context.Background(), "https://acme.wd1.myworkdayjobs.com/Careers", PlatformWorkday, "", 100, locations...)
		var got []string
		for _, j := range jobs {
			got = append(got, j.ID+" "+j.Location)
		}
		if err != nil || strings.Join(got, " | ") != want || requests != wantRequests {
			t.Errorf("%q: got %q in %d requests, err %v; want %q in %d", locations, got, requests, err, want, wantRequests)
		}
		if matched := FilterJobs(jobs, nil, locations, nil, nil); withFacets && len(matched) != len(jobs) {
			t.Errorf("%q: only %d of %d jobs match the filter", locations, len(matched), len(jobs))
		}
	}
	check([]string{"Banglore", "Bengaluru", "Remote"}, "JR2 Bangalore,India | JR3 2 Locations; Banglore | JR4 Ohio; Remote", 3)
	check([]string{"Bangalore, India"}, "JR2 Bangalore,India", 2)
	check([]string{"India"}, "JR5 Pune; India", 2) // not Indianapolis, and not only Bangalore
	check([]string{"Mumbai", " , "}, "", 1)
	check(nil, "JR1 Texas", 1)
	withFacets = false
	check([]string{"India"}, "JR1 Texas", 2) // no location filters to use
}

// Fields as Thomson Reuters sends them.
func TestWorkdayPosting(t *testing.T) {
	for _, tt := range []struct {
		posting      workdayPosting
		id, location string
	}{
		{workdayPosting{ExternalPath: "/job/India-Hyderabad-Telangana/Data-Scientist_JREQ206627-1", BulletFields: []string{"Hyderabad", "Telangana", "JREQ206627"}},
			"JREQ206627", "India Hyderabad Telangana"},
		{workdayPosting{ExternalPath: "/job/United-States-of-America-Eagan-Minnesota/Research-Manager_JREQ205579", BulletFields: []string{"Toronto; Eagan", "Ontario; Minnesota", "JREQ205579"}},
			"JREQ205579", "United States of America Eagan Minnesota; Toronto; Ontario"},
		{workdayPosting{ExternalPath: "/job/Pune/Tester", LocationsText: " Pune ", BulletFields: []string{"Full time"}},
			"/job/Pune/Tester", "Pune"},
		{workdayPosting{}, "", ""},
	} {
		id := tt.posting.id()
		if got := tt.posting.location(id); id != tt.id || got != tt.location {
			t.Errorf("id=%q location=%q, want %q, %q", id, got, tt.id, tt.location)
		}
	}
}

// Live checks against a real Workday tenant.
func TestFetchWorkdayJobs_Live(t *testing.T) {
	jobs, err := FetchJobs(context.Background(), "https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite", "", "", 3)
	if errors.Is(err, ErrRateLimited) {
		t.Skip("Workday is limiting requests from this address")
	}
	if err != nil {
		t.Fatalf("FetchJobs() error = %v", err)
	}
	if len(jobs) != 60 {
		t.Errorf("expected 3 pages x 20 = 60 jobs, got %d", len(jobs))
	}
	t.Logf("first: %+v", jobs[0])

	_, err = FetchJobs(context.Background(), "https://nvidia.wd5.myworkdayjobs.com/NoSuchSite", "", "", 1)
	if !errors.Is(err, ErrWorkdaySiteNotFound) && !errors.Is(err, ErrRateLimited) {
		t.Errorf("wrong site error = %v, want ErrWorkdaySiteNotFound", err)
	}
}
