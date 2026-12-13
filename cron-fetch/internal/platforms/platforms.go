// Package platforms loads job-system recipes from the job_platforms table
// into the fetcher, so a system added as a row is used without a redeploy.
package platforms

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
)

// Start loads the working recipes now, so the first job sync already uses
// them, then reloads them every interval until ctx ends. If loading fails
// (e.g. migration 011 isn't applied yet), the Go readers keep working and
// the last good set of recipes stays in use.
func Start(ctx context.Context, pool *pgxpool.Pool, every time.Duration) {
	refresh(ctx, pool)
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh(ctx, pool)
			}
		}
	}()
}

func refresh(ctx context.Context, pool *pgxpool.Pool) {
	rs, err := Load(ctx, pool)
	if err != nil {
		slog.Warn("platforms: loading recipes", "error", err)
		return
	}
	fetcher.SetRecipes(rs)
	slog.Info("platforms: recipes loaded", "count", len(rs))
}

// Load reads every working recipe. A row that can't be decoded is skipped
// with a warning, so one bad row doesn't stop the others.
func Load(ctx context.Context, pool *pgxpool.Pool) ([]fetcher.Recipe, error) {
	const query = `
		SELECT name, url_pattern, method, url_template, headers, body_template, paging,
			page_size, first_page, jobs_path, total_path, fields, job_url_template
		FROM job_platforms
		WHERE status = 'working'
	`
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []fetcher.Recipe
	for rows.Next() {
		var (
			r              fetcher.Recipe
			headers, field []byte
		)
		if err := rows.Scan(&r.Name, &r.URLPattern, &r.Method, &r.URLTemplate, &headers, &r.BodyTemplate, &r.Paging,
			&r.PageSize, &r.FirstPage, &r.JobsPath, &r.TotalPath, &field, &r.JobURLTemplate); err != nil {
			return nil, err
		}
		if err := decode(&r, headers, field); err != nil {
			slog.Warn("platforms: skipping recipe", "name", r.Name, "error", err)
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func decode(r *fetcher.Recipe, headers, fields []byte) error {
	if _, err := regexp.Compile(r.URLPattern); err != nil {
		return fmt.Errorf("url_pattern: %w", err)
	}
	if err := json.Unmarshal(headers, &r.Headers); err != nil {
		return fmt.Errorf("headers: %w", err)
	}
	f, err := fetcher.ParseRecipeFields(fields)
	if err != nil {
		return fmt.Errorf("fields: %w", err)
	}
	r.Fields = f
	return nil
}
