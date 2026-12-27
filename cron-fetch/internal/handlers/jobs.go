package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
	"github.com/kv13b/Crontfetch/internal/middleware"
	"github.com/kv13b/Crontfetch/internal/models"
)

// maxPagesPerFetch bounds how many result pages (15 jobs each) one request
// will read from a career site.
const maxPagesPerFetch = 100

// savedJobsMaxAge is how old the last complete sync may be for its jobs to be
// shown instead of reading the career site. It's over a day old when nothing
// syncs the company any more, such as after its owner disconnected Telegram.
const savedJobsMaxAge = 24 * time.Hour

const supportedPlatforms = "TalentBrew, Greenhouse, Workday, Lever, Ashby, SmartRecruiters, Workable, Recruitee, BeeSite, Spire2Grow"

// postgresInvalidTextRepresentation is returned when a value can't be
// parsed as the column's type, e.g. a malformed UUID in a URL.
const postgresInvalidTextRepresentation = "22P02"

type companyJobsResponse struct {
	Company      string   `json:"company"`
	TotalScanned int      `json:"total_scanned"`
	TotalMatched int      `json:"total_matched"`
	Warnings     []string `json:"warnings,omitempty"`
	// UpdatedAt is when the career site was read; nil if that isn't known.
	UpdatedAt *time.Time    `json:"updated_at"`
	Jobs      []fetcher.Job `json:"jobs"`
}

// CompanyJobs handles GET /companies/{id}/jobs: returns the company's open jobs
// that match its saved filters. They come from the last sync if that's recent,
// otherwise (or with ?refresh=true) from the career site itself. A list read
// here isn't saved: the sync would then never alert about its new jobs.
func CompanyJobs(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, ok := middleware.ClaimsFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing or invalid authorization token")
			return
		}

		company, err := getCompanyByID(r.Context(), pool, claims.UserID, r.PathValue("id"))
		if err != nil {
			if isCompanyNotFound(err) {
				writeError(w, http.StatusNotFound, "company not found")
				return
			}
			slog.Error("company jobs: looking up company", "error", err, "user_id", claims.UserID)
			writeError(w, http.StatusInternalServerError, "could not look up company")
			return
		}

		jobs, syncedAt, err := savedJobs(r.Context(), pool, company.ID)
		if err != nil {
			slog.Error("company jobs: reading saved jobs", "error", err, "company_id", company.ID)
			writeError(w, http.StatusInternalServerError, "could not read saved jobs")
			return
		}
		recent := syncedAt != nil && time.Since(*syncedAt) < savedJobsMaxAge

		updatedAt := syncedAt
		var siteWarning string
		if !recent || r.URL.Query().Get("refresh") == "true" {
			live, err := fetcher.FetchJobs(r.Context(), company.CareerURL, company.Platform, company.Board, maxPagesPerFetch)
			var partial *fetcher.PartialError
			switch {
			case err == nil:
				now := time.Now()
				jobs, updatedAt = live, &now
				if fetcher.FromFirecrawl(live) { // may be a read from hours ago
					updatedAt = nil
				}
			case errors.As(err, &partial) && !recent:
				now := time.Now()
				jobs, updatedAt = live, &now
				siteWarning = fmt.Sprintf("this career site limits how much we can read at once, so only the first %d of its %d jobs were checked", partial.Read, partial.Total)
			case syncedAt != nil:
				slog.Warn("company jobs: showing saved jobs", "error", err, "company_id", company.ID)
				siteWarning = "we couldn't read the career site just now, so these are the jobs from the last sync"
			default:
				writeFetchError(w, err, company)
				return
			}
		}

		matched := fetcher.FilterJobs(jobs, company.Roles, company.Locations, company.MinExperienceYears, company.MaxExperienceYears)
		slog.Info("company jobs: listed", "company_id", company.ID, "saved", updatedAt != nil && updatedAt == syncedAt, "scanned", len(jobs), "matched", len(matched))

		resp := companyJobsResponse{
			Company:      company.Name,
			TotalScanned: len(jobs),
			TotalMatched: len(matched),
			UpdatedAt:    updatedAt,
			Jobs:         matched,
		}
		if siteWarning != "" {
			resp.Warnings = append(resp.Warnings, siteWarning)
		}
		if company.MinExperienceYears != nil || company.MaxExperienceYears != nil {
			if fetcher.SupportsExperienceFilter(company.Platform) {
				resp.Warnings = append(resp.Warnings, "experience filters are applied on a best-effort basis: a job whose listing doesn't clearly state a required range is included rather than excluded")
			} else {
				resp.Warnings = append(resp.Warnings, "experience filters are saved but not applied for this platform — its job listings don't include enough detail to check")
			}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

// writeFetchError explains to the user why a career site couldn't be read.
func writeFetchError(w http.ResponseWriter, err error, company models.Company) {
	var unsupported *fetcher.UnsupportedPlatformError
	switch {
	case errors.Is(err, fetcher.ErrRateLimited):
		writeError(w, http.StatusServiceUnavailable, "this career site is limiting how often we can read it — try again in a minute")
		return
	case errors.As(err, &unsupported):
		slog.Warn("company jobs: unsupported platform", "platform", unsupported.Platform, "career_url", company.CareerURL)
		writeError(w, http.StatusUnprocessableEntity, "this career site uses "+unsupported.Platform+", which isn't supported yet — supported: "+supportedPlatforms)
		return
	case errors.Is(err, fetcher.ErrUnsupportedPlatform):
		slog.Warn("company jobs: unrecognised platform", "career_url", company.CareerURL)
		writeError(w, http.StatusUnprocessableEntity, "couldn't find jobs on this page — edit the company and use the link to the page that lists its jobs, not the careers home page")
		return
	case errors.Is(err, fetcher.ErrPrivateAddress):
		slog.Warn("company jobs: private address", "company_id", company.ID, "career_url", company.CareerURL)
		writeError(w, http.StatusUnprocessableEntity, "this link leads to a private network address, so we can't open it — edit the company and use its public careers page")
		return
	case errors.Is(err, fetcher.ErrWorkdaySiteNotFound):
		writeError(w, http.StatusUnprocessableEntity, "no workday career site found at the saved career_url")
		return
	case errors.Is(err, fetcher.ErrMissingBoard):
		writeError(w, http.StatusUnprocessableEntity, "this site's job board name couldn't be worked out — save the company with its platform and board name")
		return
	case errors.Is(err, fetcher.ErrBoardNotFound):
		writeError(w, http.StatusUnprocessableEntity, "no job board found with the saved board name")
		return
	}
	slog.Error("company jobs: fetching", "error", err, "company_id", company.ID, "career_url", company.CareerURL)
	writeError(w, http.StatusBadGateway, "could not fetch jobs from the career page")
}

// savedJobs returns the open jobs the sync has saved for a company, newest
// first, and when it last read the whole career site (nil if it never has).
func savedJobs(ctx context.Context, pool *pgxpool.Pool, companyID string) ([]fetcher.Job, *time.Time, error) {
	var syncedAt *time.Time
	err := pool.QueryRow(ctx, `SELECT jobs_synced_at FROM companies WHERE id = $1`, companyID).Scan(&syncedAt)
	if err != nil || syncedAt == nil {
		return nil, nil, err
	}

	rows, err := pool.Query(ctx, `
		SELECT external_id, title, location, url, experience
		FROM jobs
		WHERE company_id = $1 AND closed_at IS NULL
		ORDER BY created_at DESC, title, external_id
	`, companyID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var jobs []fetcher.Job
	for rows.Next() {
		var j fetcher.Job
		if err := rows.Scan(&j.ID, &j.Title, &j.Location, &j.URL, &j.Experience); err != nil {
			return nil, nil, err
		}
		jobs = append(jobs, j.WithSavedExperience())
	}
	return jobs, syncedAt, rows.Err()
}

// getCompanyByID scopes the lookup to userID, so asking for another user's
// company looks exactly like asking for one that doesn't exist.
func getCompanyByID(ctx context.Context, pool *pgxpool.Pool, userID, id string) (models.Company, error) {
	const query = `
		SELECT ` + companyColumns + `
		FROM companies
		WHERE id = $1 AND user_id = $2
	`

	return scanCompany(pool.QueryRow(ctx, query, id, userID))
}
