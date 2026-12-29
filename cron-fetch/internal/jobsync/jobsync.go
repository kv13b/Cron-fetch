// Package jobsync checks tracked companies for new matching jobs and
// notifies about them over Telegram.
package jobsync

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
	"github.com/kv13b/Crontfetch/internal/models"
	"github.com/kv13b/Crontfetch/internal/telegram"
)

// maxPagesPerFetch mirrors the handler's cap, so the background sync reads
// the same amount of a career site as a manual jobs request would.
const maxPagesPerFetch = 100

// SyncAll checks every tracked company whose owner has connected Telegram
// for new matching jobs, and alerts each owner in their own chat. It logs
// and continues past a single company's failure, so one broken career site
// doesn't stop the rest. Firecrawl is left out to save credits, so companies
// only it can read are synced by Sync now alone.
func SyncAll(ctx context.Context, pool *pgxpool.Pool, botToken string) {
	ctx = fetcher.Background(ctx)
	companies, err := listConnectedCompanies(ctx, pool)
	if err != nil {
		slog.Error("jobsync: listing companies", "error", err)
		return
	}

	slog.Info("jobsync: starting sync", "companies", len(companies))
	for _, c := range companies {
		if _, err := SyncCompany(ctx, pool, botToken, c.ChatID, c.Company); err != nil {
			slog.Error("jobsync: syncing company", "error", err, "company_id", c.ID, "name", c.Name)
		}
	}
}

// SyncCompanyByID runs the same check-and-notify cycle as SyncAll, but for
// one company, alerting its owner. Useful to verify the sync logic against a
// single company without waiting for a full run.
func SyncCompanyByID(ctx context.Context, pool *pgxpool.Pool, botToken, companyID string) error {
	c, err := getCompanyByID(ctx, pool, companyID)
	if err != nil {
		return fmt.Errorf("looking up company: %w", err)
	}
	if c.ChatID == "" {
		return fmt.Errorf("the company's owner hasn't connected Telegram")
	}
	_, err = SyncCompany(ctx, pool, botToken, c.ChatID, c.Company)
	return err
}

// SyncCompany checks one company for new matching jobs, records them and
// notifies about them. It returns how many jobs were new; a first sync
// records a silent baseline and returns 0.
func SyncCompany(ctx context.Context, pool *pgxpool.Pool, botToken, chatID string, c models.Company) (int, error) {
	jobs, err := fetcher.FetchJobs(ctx, c.CareerURL, c.Platform, c.Board, maxPagesPerFetch, c.Locations...)
	if err != nil {
		return 0, fmt.Errorf("fetching jobs: %w", err)
	}

	// A company with no rows yet is being synced for the first time: record
	// its current jobs as a baseline instead of notifying about all of them
	// at once, since they aren't newly posted, just newly tracked. Every job
	// read is recorded, not just matches, so a company whose filters match
	// nothing today still has a baseline and its first real match is alerted.
	seenBefore, err := hasSeenJobs(ctx, pool, c.ID, fetcher.FromFirecrawl(jobs))
	if err != nil {
		return 0, fmt.Errorf("checking sync history: %w", err)
	}

	recorded, err := saveJobs(ctx, pool, c, jobs)
	if err != nil {
		return 0, fmt.Errorf("recording jobs: %w", err)
	}

	if !seenBefore {
		slog.Info("jobsync: baseline recorded", "company_id", c.ID, "name", c.Name, "jobs", len(jobs))
		return 0, nil
	}

	newJobs := fetcher.FilterJobs(recorded, c.Roles, c.Locations, c.MinExperienceYears, c.MaxExperienceYears)
	slog.Info("jobsync: synced", "company_id", c.ID, "name", c.Name, "jobs", len(jobs), "new", len(recorded), "new_matching", len(newJobs))
	for _, j := range newJobs {
		text := fmt.Sprintf("New job at %s: %s (%s)\n%s", c.Name, j.Title, j.Location, j.URL)
		if err := telegram.SendMessage(ctx, botToken, chatID, text); err != nil {
			// Keep notifying about the rest; the job is already recorded,
			// so a retry of the whole sync wouldn't re-send this one anyway.
			slog.Error("jobsync: sending telegram notification", "error", err, "company_id", c.ID, "job_id", j.ID)
		}
	}
	return len(newJobs), nil
}
