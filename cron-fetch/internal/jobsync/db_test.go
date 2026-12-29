package jobsync

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
	"github.com/kv13b/Crontfetch/internal/models"
)

// Needs a migrated database: set JOBSYNC_TEST_DATABASE_URL to run it. It works
// on a user of its own, deleted at the end.
func TestSaveJobs(t *testing.T) {
	dbURL := os.Getenv("JOBSYNC_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("JOBSYNC_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var userID string
	email := fmt.Sprintf("save-jobs-%d@test.invalid", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, name) VALUES ($1, '', 'test') RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)

	c := models.Company{CareerURL: "https://acme.test", Locations: []string{"Pune"}}
	if err := pool.QueryRow(ctx, `INSERT INTO companies (user_id, name, career_url, locations) VALUES ($1, 'Acme', $2, $3) RETURNING id`, userID, c.CareerURL, c.Locations).Scan(&c.ID); err != nil {
		t.Fatal(err)
	}
	seen := func(step string, fromFirecrawl, want bool) {
		t.Helper()
		if got, err := hasSeenJobs(ctx, pool, c.ID, fromFirecrawl); err != nil || got != want {
			t.Errorf("%s: hasSeenJobs(firecrawl=%v) = %v, %v; want %v", step, fromFirecrawl, got, err, want)
		}
	}

	seen("never synced", false, false)
	if _, err := saveJobs(ctx, pool, c, nil); err != nil {
		t.Fatal(err)
	}
	seen("synced, no openings yet", false, true) // so the first opening is alerted

	moved := c
	moved.Locations = []string{"Mumbai"}
	if _, err := saveJobs(ctx, pool, moved, []fetcher.Job{{ID: "1", Title: "A"}}); err == nil {
		t.Error("jobs read for other locations were saved")
	}
	added, err := saveJobs(ctx, pool, c, []fetcher.Job{{ID: "1", Title: "A"}})
	if err != nil || len(added) != 1 {
		t.Errorf("saveJobs() = %d new, %v; want 1", len(added), err)
	}
	seen("jobs saved", false, true)
	seen("jobs saved", true, false)
}
