package platforms

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
)

// FirecrawlReads keeps paid Firecrawl reads in the firecrawl_reads table.
type FirecrawlReads struct{ Pool *pgxpool.Pool }

// Load returns the page's last read, with a zero time if there is none.
func (f FirecrawlReads) Load(ctx context.Context, careerURL string) ([]fetcher.Job, time.Time, error) {
	var raw []byte
	var readAt time.Time
	err := f.Pool.QueryRow(ctx, `SELECT jobs, read_at FROM firecrawl_reads WHERE career_url = $1`, careerURL).Scan(&raw, &readAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	var jobs []fetcher.Job
	err = json.Unmarshal(raw, &jobs)
	return jobs, readAt, err
}

// Save replaces the page's last read.
func (f FirecrawlReads) Save(ctx context.Context, careerURL string, jobs []fetcher.Job) error {
	raw, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	_, err = f.Pool.Exec(ctx, `
		INSERT INTO firecrawl_reads (career_url, jobs) VALUES ($1, $2)
		ON CONFLICT (career_url) DO UPDATE SET jobs = EXCLUDED.jobs, read_at = now()
	`, careerURL, raw)
	return err
}
