package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/jobsync"
	"github.com/kv13b/Crontfetch/internal/jwt"
	"github.com/kv13b/Crontfetch/internal/middleware"
)

// careerSite is a career page listing jobs as JobPosting data; down makes it fail.
type careerSite struct {
	titles []string
	down   bool
	reads  int
}

func (s *careerSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.down {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/search-jobs") { // only TalentBrew sites have it
		http.NotFound(w, r)
		return
	}
	s.reads++
	for _, title := range s.titles {
		fmt.Fprintf(w, `<script type="application/ld+json">{"@type":"JobPosting","title":%q,"url":"/jobs/%s"}</script>`, title, title)
	}
}

// Needs a migrated database: set HANDLERS_TEST_DATABASE_URL to run it. It works
// on a user of its own, deleted at the end, and sends no Telegram messages:
// the company's role filter matches none of the jobs that appear later.
func TestCompanyJobs_Saved(t *testing.T) {
	dbURL := os.Getenv("HANDLERS_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("HANDLERS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	site := &careerSite{titles: []string{"Engineer-A", "Engineer-B"}}
	srv := httptest.NewServer(site)
	defer srv.Close()

	var userID string
	email := fmt.Sprintf("saved-jobs-%d@test.invalid", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, name) VALUES ($1, '', 'test') RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)

	fields := companyFields{Name: "Acme", CareerURL: srv.URL + "/careers", Roles: []string{"engineer"}, Locations: []string{}}
	company, err := insertCompany(ctx, pool, userID, fields)
	if err != nil {
		t.Fatal(err)
	}

	const secret = "test-secret"
	token, err := jwt.GenerateToken(userID, email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /companies/{id}/jobs", middleware.Auth(secret)(CompanyJobs(pool)))

	// check opens the Jobs page and compares the titles, whether the site was
	// read, and whether there's a warning.
	check := func(step, query string, wantStatus int, wantTitles string, wantLive, wantWarning bool) {
		t.Helper()
		before := site.reads
		req := httptest.NewRequest("GET", "/companies/"+company.ID+"/jobs"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var got companyJobsResponse
		json.Unmarshal(rec.Body.Bytes(), &got)
		var titles []string
		for _, j := range got.Jobs {
			titles = append(titles, j.Title)
		}
		if rec.Code != wantStatus || strings.Join(titles, " ") != wantTitles || (site.reads > before) != wantLive || (len(got.Warnings) > 0) != wantWarning {
			t.Fatalf("%s: status=%d titles=%v live=%v warnings=%v", step, rec.Code, titles, site.reads > before, got.Warnings)
		}
		if wantStatus == http.StatusOK && got.UpdatedAt == nil {
			t.Errorf("%s: no updated_at", step)
		}
	}
	sync := func(step string) {
		t.Helper()
		c, err := getCompanyByID(ctx, pool, userID, company.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := jobsync.SyncCompany(ctx, pool, "", "", c); err != nil || n != 0 {
			t.Fatalf("%s: SyncCompany() = %d, %v; want no alerts", step, n, err)
		}
	}

	check("never synced", "", 200, "Engineer-A Engineer-B", true, false)
	site.down = true
	check("never synced, site down", "", 502, "", false, false)
	site.down = false

	sync("baseline")
	check("synced", "", 200, "Engineer-A Engineer-B", false, false)

	site.titles = []string{"Engineer-B", "Designer-C"}
	check("saved list is unchanged until a sync", "", 200, "Engineer-A Engineer-B", false, false)
	check("refresh", "?refresh=true", 200, "Engineer-B", true, false)
	site.down = true
	check("refresh, site down", "?refresh=true", 200, "Engineer-A Engineer-B", false, true)
	site.down = false

	sync("A removed, C added")
	check("removed job is gone", "", 200, "Engineer-B", false, false)

	site.titles = []string{"Engineer-A", "Engineer-B", "Designer-C"}
	sync("A is back, without an alert")
	check("returned job is shown", "", 200, "Engineer-A Engineer-B", false, false)

	if _, err := pool.Exec(ctx, `UPDATE companies SET jobs_synced_at = now() - interval '2 days' WHERE id = $1`, company.ID); err != nil {
		t.Fatal(err)
	}
	check("old sync", "", 200, "Engineer-A Engineer-B", true, false)
	site.down = true
	check("old sync, site down", "", 200, "Engineer-A Engineer-B", false, true)
	site.down = false

	// Editing filters keeps the saved jobs; a new link drops them.
	sync("before editing")
	saved := func() (n int, synced bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM jobs WHERE company_id = c.id), jobs_synced_at IS NOT NULL FROM companies c WHERE id = $1`, company.ID).Scan(&n, &synced); err != nil {
			t.Fatal(err)
		}
		return n, synced
	}
	fields.Roles = []string{"designer"}
	if _, err := updateCompany(ctx, pool, userID, company.ID, fields); err != nil {
		t.Fatal(err)
	}
	if n, synced := saved(); n != 3 || !synced {
		t.Errorf("after a filter edit: %d saved jobs, synced=%v; want 3, true", n, synced)
	}
	check("new filter applies to saved jobs", "", 200, "Designer-C", false, false)

	stale, err := getCompanyByID(ctx, pool, userID, company.ID) // as read by a sync already under way
	if err != nil {
		t.Fatal(err)
	}
	fields.CareerURL = srv.URL + "/new-careers"
	if _, err := updateCompany(ctx, pool, "00000000-0000-0000-0000-000000000000", company.ID, fields); err == nil {
		t.Error("another user could update the company")
	}
	if n, _ := saved(); n != 3 {
		t.Errorf("another user's update left %d saved jobs, want 3", n)
	}
	if _, err := updateCompany(ctx, pool, userID, company.ID, fields); err != nil {
		t.Fatal(err)
	}
	if n, synced := saved(); n != 0 || synced {
		t.Errorf("after a new link: %d saved jobs, synced=%v; want 0, false", n, synced)
	}
	if _, err := jobsync.SyncCompany(ctx, pool, "", "", stale); err == nil {
		t.Error("a sync of the old link was saved")
	}
	if n, _ := saved(); n != 0 {
		t.Errorf("a sync of the old link saved %d jobs", n)
	}

	// Where only the company's locations are read, new ones drop the saved jobs.
	for _, tt := range []struct {
		platform, location string
		want               int
	}{{"workday", "Pune", 0}, {"", "Pune", 0}, {"greenhouse", "Pune", 1}, {"workday", "India", 1}} {
		if _, err := pool.Exec(ctx, `UPDATE companies SET platform = $2, locations = '{India}', jobs_synced_at = now() WHERE id = $1`, company.ID, tt.platform); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO jobs (company_id, external_id, title, location, url) VALUES ($1, 'x', 'X', '', '') ON CONFLICT DO NOTHING`, company.ID); err != nil {
			t.Fatal(err)
		}
		fields.Platform, fields.Locations = tt.platform, []string{tt.location}
		if _, err := updateCompany(ctx, pool, userID, company.ID, fields); err != nil {
			t.Fatal(err)
		}
		if n, synced := saved(); n != tt.want || synced != (tt.want == 1) {
			t.Errorf("%q moved from India to %s: %d saved jobs, synced=%v; want %d", tt.platform, tt.location, n, synced, tt.want)
		}
	}
}
