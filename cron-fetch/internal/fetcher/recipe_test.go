package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// seedRecipes mirrors migrations/012_seed_greenhouse_lever_recipes.sql, with
// the API host replaced by base. Change both together.
func seedRecipes(t *testing.T, base string) map[string]Recipe {
	t.Helper()
	fields := func(s string) map[string]Paths {
		f, err := ParseRecipeFields([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	return map[string]Recipe{
		PlatformGreenhouse: {
			Name: PlatformGreenhouse, Method: "GET", JobsPath: "jobs",
			URLTemplate: base + "/v1/boards/{board}/jobs?content=true",
			Fields: fields(`{"id": "id", "title": "title", "url": "absolute_url", "description": "content",
				"location": ["location.name", "metadata[name~location].value"]}`),
		},
		PlatformLever: {
			Name: PlatformLever, Method: "GET",
			URLTemplate: base + "/v0/postings/{board}?mode=json",
			Fields: fields(`{"id": "id", "title": "text", "url": "hostedUrl", "description": "descriptionPlain",
				"location": ["categories.allLocations", "categories.location"]}`),
		},
	}
}

const greenhouseFixture = `{"jobs": [
	{"id": 4012345678901, "title": " Backend Engineer ", "absolute_url": "https://boards.greenhouse.io/acme/jobs/4012345678901",
	 "content": "&lt;p&gt;You have 3-5 years of experience.&lt;/p&gt;",
	 "location": {"name": "Hybrid"},
	 "metadata": [
		{"name": "Office Location", "value": ["Bengaluru", "Pune"]},
		{"name": "Team", "value": "Platform"},
		{"name": "Second location", "value": null}]},
	{"id": 2, "title": "Designer", "absolute_url": "https://boards.greenhouse.io/acme/jobs/2",
	 "content": "", "location": {"name": "Remote"}, "metadata": []}
]}`

const leverFixture = `[
	{"id": "a1", "text": "Data Scientist", "hostedUrl": "https://jobs.lever.co/acme/a1",
	 "descriptionPlain": "Needs 5+ years in ML.",
	 "categories": {"location": "Bengaluru", "allLocations": ["Bengaluru", "Remote - India"]}},
	{"id": "a2", "text": "Recruiter", "hostedUrl": "https://jobs.lever.co/acme/a2",
	 "descriptionPlain": "", "categories": {"location": "Mumbai"}}
]`

// TestRecipesMatchGoReaders checks the Greenhouse and Lever recipes give
// exactly what the Go readers they replace give, for the same responses.
func TestRecipesMatchGoReaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/boards/acme/jobs":
			fmt.Fprint(w, greenhouseFixture)
		case "/v0/postings/acme":
			fmt.Fprint(w, leverFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldGH, oldLever := greenhouseAPIBase, leverAPIBase
	greenhouseAPIBase, leverAPIBase = srv.URL+"/v1/boards", srv.URL+"/v0/postings"
	defer func() { greenhouseAPIBase, leverAPIBase = oldGH, oldLever }()

	goReaders := map[string]func() ([]Job, error){
		PlatformGreenhouse: func() ([]Job, error) { return FetchGreenhouseJobs(context.Background(), "acme") },
		PlatformLever:      func() ([]Job, error) { return FetchLeverJobs(context.Background(), "acme") },
	}
	for name, r := range seedRecipes(t, srv.URL) {
		t.Run(name, func(t *testing.T) {
			want, err := goReaders[name]()
			if err != nil {
				t.Fatal(err)
			}
			got, err := FetchRecipeJobs(context.Background(), r, "", "acme", 0)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("recipe gave\n%+v\nGo reader gave\n%+v", got, want)
			}
			if len(got) != 2 || got[0].Experience == "" {
				t.Errorf("fixture not read as expected: %+v", got)
			}
		})

		// An unknown board is reported the same way as by the Go readers.
		if _, err := FetchRecipeJobs(context.Background(), r, "", "nope", 0); err != ErrBoardNotFound {
			t.Errorf("%s unknown board: err = %v, want ErrBoardNotFound", name, err)
		}
		if _, err := FetchRecipeJobs(context.Background(), r, "", "", 0); err != ErrMissingBoard {
			t.Errorf("%s no board: err = %v, want ErrMissingBoard", name, err)
		}
	}
}

func TestFetchJobs_UsesRecipe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"items": [{"Title": "From recipe", "Id": 9}]}`)
	}))
	defer srv.Close()

	SetRecipes([]Recipe{{Name: "oracle", URLTemplate: srv.URL + "/{board}", JobsPath: "items",
		Fields: map[string]Paths{"title": {"Title"}, "id": {"Id"}}, JobURLTemplate: "https://x.test/{board}/job/{id}"}})
	defer SetRecipes(nil)

	jobs, err := FetchJobs(context.Background(), "https://x.test", "oracle", "site1", 1)
	if err != nil || len(jobs) != 1 || jobs[0].Title != "From recipe" || jobs[0].URL != "https://x.test/site1/job/9" {
		t.Fatalf("FetchJobs() = %+v, %v", jobs, err)
	}
}

func TestFetchRecipeJobs_Paging(t *testing.T) {
	var offsets []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		off := r.URL.Query().Get("offset")
		offsets = append(offsets, off)
		var body strings.Builder
		var titles []string
		switch off {
		case "0":
			titles = []string{"a", "b"}
		case "2":
			titles = []string{"c"} // short page mid-way, as Oracle sometimes returns
		case "4":
			titles = []string{"e", "f"}
		}
		items := make([]map[string]string, 0, len(titles))
		for _, ti := range titles {
			items = append(items, map[string]string{"t": ti, "id": ti})
		}
		json.NewEncoder(&body).Encode(map[string]any{"total": 5, "data": items})
		fmt.Fprint(w, body.String())
	}))
	defer srv.Close()

	r := Recipe{Name: "paged", URLTemplate: srv.URL + "?offset={offset}&limit={size}", Paging: "offset", PageSize: 2,
		JobsPath: "data", TotalPath: "total", Fields: map[string]Paths{"title": {"t"}, "id": {"id"}}}
	jobs, err := FetchRecipeJobs(context.Background(), r, "", "", 0)
	if err != nil || len(jobs) != 5 || strings.Join(offsets, ",") != "0,2,4" {
		t.Fatalf("got %d jobs from offsets %v, err %v; want 5 from 0,2,4 (the short page isn't the end)", len(jobs), offsets, err)
	}

	offsets = nil
	if jobs, _ := FetchRecipeJobs(context.Background(), r, "", "", 2); len(jobs) != 3 || len(offsets) != 2 {
		t.Errorf("maxPages 2: got %d jobs from offsets %v, want 3 from 2 pages", len(jobs), offsets)
	}
}

func TestLookup(t *testing.T) {
	var data any
	json.Unmarshal([]byte(`{"a": [{"b": {"c": "x"}}, {"b": {"c": ["y", "z"]}}],
		"meta": [{"name": "Office Location", "value": "Pune"}, {"name": "Team", "value": "Ops"}]}`), &data)
	tests := map[string][]string{
		"a.b.c":                     {"x", "y", "z"},
		"meta[name~location].value": {"Pune"},
		"meta[name~LOCATION].value": {"Pune"},
		"missing.path":              nil,
		"a.b.c.deeper":              nil,
	}
	for path, want := range tests {
		var got []string
		for _, v := range lookup(data, path) {
			got = append(got, jsonText(v))
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("lookup(%q) = %v, want %v", path, got, want)
		}
	}
}

// oracleRecipe mirrors migrations/013_seed_oracle_recipe.sql, except that
// requests go to base instead of the company's own Oracle server.
func oracleRecipe(t *testing.T, base string) Recipe {
	t.Helper()
	fields, err := ParseRecipeFields([]byte(`{"id": "Id", "title": "Title", "description": "ShortDescriptionStr",
		"location": ["PrimaryLocation", "secondaryLocations.Name"]}`))
	if err != nil {
		t.Fatal(err)
	}
	return Recipe{
		Name:           "oracle",
		URLPattern:     `https://(?P<host>[A-Za-z0-9.-]+\.oraclecloud\.com)(?::443)?/(?:hcmUI/CandidateExperience/[A-Za-z-]+/sites/|hcmRestApi/CandidateExperience/siteFavicon/[A-Za-z0-9.-]+\?siteNumber=)(?P<site>[A-Za-z0-9_]+)`,
		Method:         "GET",
		URLTemplate:    base + "/{host}/hcmRestApi/resources/latest/recruitingCEJobRequisitions?onlyData=true&expand=requisitionList.secondaryLocations&finder=findReqs;siteNumber={site},limit={size},offset={offset}",
		Paging:         "offset",
		PageSize:       2,
		JobsPath:       "items.requisitionList",
		TotalPath:      "items.TotalJobsCount",
		Fields:         fields,
		JobURLTemplate: "https://{host}/hcmUI/CandidateExperience/en/sites/{site}/job/{id}",
	}
}

func TestOracleRecipe(t *testing.T) {
	var finders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/acme.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions" {
			http.NotFound(w, r)
			return
		}
		// Oracle's finder uses ";", which Go's query parser rejects, so read it raw.
		_, finder, _ := strings.Cut(r.URL.RawQuery, "finder=")
		finders = append(finders, finder)
		reqs := `[{"Id": "11", "Title": "Java Developer", "PrimaryLocation": "Bengaluru, Karnataka, India",
				"ShortDescriptionStr": "3-6 years of Java.", "secondaryLocations": [{"Name": "Hyderabad, India"}]},
			{"Id": "12", "Title": "QA Engineer", "PrimaryLocation": "Pune, India", "secondaryLocations": []}]`
		if strings.HasSuffix(finder, "offset=2") {
			reqs = `[{"Id": "13", "Title": "Manager", "PrimaryLocation": "Austin, TX, United States"}]`
		}
		fmt.Fprintf(w, `{"items": [{"TotalJobsCount": 3, "requisitionList": %s}], "hasMore": false}`, reqs)
	}))
	defer srv.Close()

	SetRecipes([]Recipe{oracleRecipe(t, srv.URL)})
	defer SetRecipes(nil)

	careerURL := "https://acme.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/requisitions"
	if p, b := DetectPlatform(careerURL); p != "oracle" || b != "" {
		t.Fatalf("DetectPlatform() = %q, %q; want oracle with no board", p, b)
	}
	if !IsKnownPlatform("oracle") || NeedsBoard("oracle") || !SupportsExperienceFilter("oracle") {
		t.Error("oracle should be known, need no board, and support the experience filter")
	}

	jobs, err := FetchJobs(context.Background(), careerURL, "oracle", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(finders, " | ") != "findReqs;siteNumber=CX_1,limit=2,offset=0 | findReqs;siteNumber=CX_1,limit=2,offset=2" {
		t.Errorf("requests: %v", finders)
	}
	if len(jobs) != 3 {
		t.Fatalf("got %d jobs, want 3: %+v", len(jobs), jobs)
	}
	first := jobs[0]
	if first.ID != "11" || first.Location != "Bengaluru, Karnataka, India; Hyderabad, India" || first.Experience != "3-6 years" ||
		first.URL != "https://acme.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/job/11" {
		t.Errorf("first job = %+v", first)
	}

	// A company's own page that links to its Oracle site: the link is the board.
	page := `<a href="` + careerURL + `">See all jobs</a>`
	d := scanPage(page)
	if d.Platform != "oracle" || !d.Usable() {
		t.Fatalf("scanPage() = %+v, want a usable oracle detection", d)
	}
	if jobs, err := FetchJobs(context.Background(), "https://acme.com/careers", d.Platform, d.Board, 100); err != nil || len(jobs) != 3 {
		t.Errorf("via linked page: %d jobs, %v", len(jobs), err)
	}

	// Oracle's site on the company's own domain, as Honeywell has: only the favicon links name it.
	page = `<link rel="icon" href="https://acme.fa.em2.oraclecloud.com:443/hcmRestApi/CandidateExperience/siteFavicon/favicon-16x16.png?siteNumber=CX_1&size=16x16">`
	d = scanPage(page)
	if jobs, err := FetchJobs(context.Background(), "https://careers.acme.com/en/sites/Acme", d.Platform, d.Board, 100); err != nil || len(jobs) != 3 {
		t.Errorf("own domain: detected %+v, %d jobs, %v", d, len(jobs), err)
	}

	// Neither the URL nor a board says which Oracle site: report it, don't guess.
	if _, err := FetchJobs(context.Background(), "https://acme.com/careers", "oracle", "", 100); err != ErrMissingBoard {
		t.Errorf("no site: err = %v, want ErrMissingBoard", err)
	}
}
