package jobsync

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
	"github.com/kv13b/Crontfetch/internal/models"
)

// ownedCompany is a company plus the Telegram chat its owner connected, so
// each company's alerts go to the person tracking it. ChatID is "" if the
// owner hasn't connected Telegram.
type ownedCompany struct {
	models.Company
	ChatID string
}

// syncCompanyColumns and scanOwnedCompany must stay in the same order.
const syncCompanyColumns = `c.id, c.name, c.career_url, c.platform, c.board,
	c.min_experience_years, c.max_experience_years, c.roles, c.locations,
	coalesce(u.telegram_chat_id, '')`

// listConnectedCompanies returns every tracked company whose owner has
// connected Telegram, across all users. Companies of owners who haven't are
// left out, so their jobs aren't recorded as seen without an alert.
func listConnectedCompanies(ctx context.Context, pool *pgxpool.Pool) ([]ownedCompany, error) {
	const query = `
		SELECT ` + syncCompanyColumns + `
		FROM companies c JOIN users u ON u.id = c.user_id
		WHERE u.telegram_chat_id IS NOT NULL
	`

	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	companies := make([]ownedCompany, 0)
	for rows.Next() {
		c, err := scanOwnedCompany(rows)
		if err != nil {
			return nil, err
		}
		companies = append(companies, c)
	}
	return companies, rows.Err()
}

// getCompanyByID reads one company by id with its owner's chat, regardless
// of owner — jobsync is a background job, not a per-user request.
func getCompanyByID(ctx context.Context, pool *pgxpool.Pool, id string) (ownedCompany, error) {
	const query = `
		SELECT ` + syncCompanyColumns + `
		FROM companies c JOIN users u ON u.id = c.user_id
		WHERE c.id = $1
	`

	return scanOwnedCompany(pool.QueryRow(ctx, query, id))
}

// rowScanner is satisfied by both pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanOwnedCompany(row rowScanner) (ownedCompany, error) {
	var c ownedCompany
	err := row.Scan(&c.ID, &c.Name, &c.CareerURL, &c.Platform, &c.Board,
		&c.MinExperienceYears, &c.MaxExperienceYears, &c.Roles, &c.Locations, &c.ChatID)
	return c, err
}

// hasSeenJobs reports whether any job has ever been recorded for a company,
// which distinguishes its first sync (record a baseline) from later ones
// (notify about anything new). Jobs read by Firecrawl and by other readers
// count separately: their IDs differ, so when a company switches between them
// every job looks new and needs a fresh baseline. A sync that found no jobs at
// all counts too, such as one for a city with no openings yet.
func hasSeenJobs(ctx context.Context, pool *pgxpool.Pool, companyID string, fromFirecrawl bool) (bool, error) {
	const query = `
		SELECT EXISTS(SELECT 1 FROM jobs WHERE company_id = $1 AND starts_with(external_id, $2) = $3)
		    OR EXISTS(SELECT 1 FROM companies c WHERE id = $1 AND jobs_synced_at IS NOT NULL
		              AND NOT EXISTS(SELECT 1 FROM jobs WHERE company_id = c.id))`

	var exists bool
	err := pool.QueryRow(ctx, query, companyID, fetcher.FirecrawlIDPrefix, fromFirecrawl).Scan(&exists)
	return exists, err
}

// saveJobs makes the company's saved jobs match a complete read of its career
// site and returns the ones never recorded before: those genuinely new since
// the last sync. Jobs no longer listed are marked closed, not deleted, so one
// that comes back isn't taken for new. The company_id+external_id uniqueness
// constraint is what makes "never recorded" safe to rely on even if two syncs
// somehow overlapped.
func saveJobs(ctx context.Context, pool *pgxpool.Pool, c models.Company, jobs []fetcher.Job) ([]fetcher.Job, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Reading a big site takes minutes: don't save its jobs if the user has
	// switched the company to another link or other locations meanwhile.
	tag, err := tx.Exec(ctx, `UPDATE companies SET jobs_synced_at = now() WHERE id = $1 AND career_url = $2 AND locations = $3`, c.ID, c.CareerURL, c.Locations)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errors.New("the company was changed or removed during the sync")
	}

	newJobs, err := upsertJobs(ctx, tx, c.ID, jobs)
	if err != nil {
		return nil, err
	}

	// now() stays the same for the whole transaction, so older means not in jobs.
	_, err = tx.Exec(ctx, `UPDATE jobs SET closed_at = now() WHERE company_id = $1 AND closed_at IS NULL AND last_seen_at < now()`, c.ID)
	if err != nil {
		return nil, err
	}
	return newJobs, tx.Commit(ctx)
}

func upsertJobs(ctx context.Context, tx pgx.Tx, companyID string, jobs []fetcher.Job) ([]fetcher.Job, error) {
	const query = `
		INSERT INTO jobs (company_id, external_id, title, location, url, experience)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (company_id, external_id) DO UPDATE
			SET title = EXCLUDED.title, location = EXCLUDED.location, url = EXCLUDED.url,
			    experience = EXCLUDED.experience, last_seen_at = now(), closed_at = NULL
		RETURNING (xmax = 0)
	`

	// One round trip for the whole list: a big career site has thousands of
	// jobs, and the database may be far from the server.
	batch := &pgx.Batch{}
	for _, j := range jobs {
		batch.Queue(query, companyID, j.ID, j.Title, j.Location, j.URL, j.Experience)
	}
	results := tx.SendBatch(ctx, batch)
	defer results.Close()

	var newJobs []fetcher.Job
	for _, j := range jobs {
		var inserted bool
		if err := results.QueryRow().Scan(&inserted); err != nil {
			return nil, err
		}
		if inserted {
			newJobs = append(newJobs, j)
		}
	}
	return newJobs, nil
}
