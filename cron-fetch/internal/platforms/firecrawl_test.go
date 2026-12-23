package platforms

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/fetcher"
)

// Needs a migrated database: set PLATFORMS_TEST_DATABASE_URL to run it.
func TestFirecrawlReads(t *testing.T) {
	dbURL := os.Getenv("PLATFORMS_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("PLATFORMS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const page = "https://firecrawl-reads-test.invalid/careers"
	defer pool.Exec(ctx, `DELETE FROM firecrawl_reads WHERE career_url = $1`, page)

	reads := FirecrawlReads{Pool: pool}
	if jobs, at, err := reads.Load(ctx, page); err != nil || jobs != nil || !at.IsZero() {
		t.Fatalf("before saving: %v, %v, %v", jobs, at, err)
	}
	for _, want := range [][]fetcher.Job{{{ID: "fc:1", Title: "Engineer", Location: "Pune", URL: "https://x.invalid/1"}}, nil} {
		if err := reads.Save(ctx, page, want); err != nil {
			t.Fatal(err)
		}
		jobs, at, err := reads.Load(ctx, page)
		if err != nil || !reflect.DeepEqual(jobs, want) || time.Since(at).Abs() > time.Minute {
			t.Errorf("Load() = %v, %v, %v; want %v", jobs, at, err, want)
		}
	}
}
