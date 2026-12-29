package fetcher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

const (
	PlatformTalentBrew      = "talentbrew"
	PlatformGreenhouse      = "greenhouse"
	PlatformWorkday         = "workday"
	PlatformLever           = "lever"
	PlatformAshby           = "ashby"
	PlatformSmartRecruiters = "smartrecruiters"
	PlatformWorkable        = "workable"
	PlatformRecruitee       = "recruitee"
	PlatformBeeSite         = "beesite"
	PlatformSpire2Grow      = "spire2grow"
)

var (
	// ErrMissingBoard means a platform that needs a board name has none to look up.
	ErrMissingBoard = errors.New("board name is required")
	// ErrBoardNotFound means the platform has no job board with that name.
	ErrBoardNotFound = errors.New("job board not found")
	// ErrWorkdaySiteNotFound means the Workday tenant has no career site with that name.
	ErrWorkdaySiteNotFound = errors.New("workday career site not found")
	// ErrRateLimited means the career site is refusing requests for a while.
	ErrRateLimited = errors.New("career site is limiting requests, try again in a minute")
)

// PartialError comes with the jobs read before the career site started
// limiting requests. Such a list is fine to show but not to record: the jobs
// missing from it would look new next time.
type PartialError struct{ Read int }

func (e *PartialError) Error() string {
	return fmt.Sprintf("career site limited requests after %d jobs", e.Read)
}

func (e *PartialError) Unwrap() error { return ErrRateLimited }

type backgroundKey struct{}

// Background marks ctx as automatic work with nobody waiting on it: FetchJobs
// then waits out rate limits, and never spends Firecrawl credits.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

func isBackground(ctx context.Context) bool { return ctx.Value(backgroundKey{}) != nil }

// IsKnownPlatform reports whether p is a platform value companies may store:
// one with a Go reader, or one with a recipe.
func IsKnownPlatform(p string) bool {
	if _, ok := recipeFor(p); ok {
		return true
	}
	switch p {
	case PlatformTalentBrew, PlatformGreenhouse, PlatformWorkday, PlatformLever,
		PlatformAshby, PlatformSmartRecruiters, PlatformWorkable, PlatformRecruitee, PlatformBeeSite, PlatformSpire2Grow:
		return true
	}
	return false
}

// NeedsBoard reports whether reading the platform requires a board name (the
// company's slug on it). TalentBrew and Workday work from the career URL alone.
func NeedsBoard(platform string) bool {
	if r, ok := recipeFor(platform); ok { // a recipe needs one only if it uses {board}
		return strings.Contains(r.URLTemplate+r.BodyTemplate, "{board}")
	}
	return IsKnownPlatform(platform) && platform != PlatformTalentBrew && platform != PlatformWorkday
}

// DetectPlatform guesses the platform (and board name) from the URL alone.
// It returns "" when the URL doesn't reveal it, e.g. a company hosting its
// own careers page in front of Greenhouse.
func DetectPlatform(careerURL string) (platform, board string) {
	u, err := url.Parse(careerURL)
	if err != nil {
		return "", ""
	}

	if r, _, ok := recipeMatching(careerURL); ok {
		return r.Name, ""
	}

	host := strings.ToLower(u.Hostname())
	if ws, ok := spire2growWorkspaces[host]; ok {
		return PlatformSpire2Grow, ws
	}
	firstSegment := func() string {
		return strings.Split(strings.Trim(u.Path, "/"), "/")[0]
	}

	switch {
	case host == "boards.greenhouse.io" || host == "job-boards.greenhouse.io":
		if firstSegment() == "embed" {
			return PlatformGreenhouse, u.Query().Get("for")
		}
		return PlatformGreenhouse, firstSegment()
	case strings.HasSuffix(host, ".myworkdayjobs.com"):
		return PlatformWorkday, ""
	case host == "jobs.lever.co":
		return PlatformLever, firstSegment()
	case host == "jobs.ashbyhq.com":
		return PlatformAshby, firstSegment()
	case host == "jobs.smartrecruiters.com" || host == "careers.smartrecruiters.com":
		return PlatformSmartRecruiters, firstSegment()
	case host == "apply.workable.com":
		return PlatformWorkable, firstSegment()
	case strings.HasSuffix(host, ".recruitee.com"):
		sub := strings.TrimSuffix(host, ".recruitee.com")
		if sub == "www" || sub == "api" || sub == "app" || strings.Contains(sub, ".") {
			return "", ""
		}
		return PlatformRecruitee, sub
	}
	return "", ""
}

// FetchJobs picks a fetcher for the company and returns its listings.
// platform and board are what was saved for the company (see Detect); when
// no platform is saved, it is detected now. If nothing is recognised, the
// page is tried as TalentBrew, then for embedded JobPosting data (see
// jsonLDJobs); only if both find nothing is ErrUnsupportedPlatform returned.
// A page we can't read for any reason, such as a site that blocks us, is then
// tried with Firecrawl if it's configured. Firecrawl costs credits, so a
// company with a saved platform never uses it.
//
// locations are the company's location filters. Sites too big to read whole
// (Workday) use them to list only those jobs; the others return every job, so
// the result still needs FilterJobs.
//
// With a *PartialError, the jobs read so far are returned too.
func FetchJobs(ctx context.Context, careerURL, platform, board string, maxPages int, locations ...string) ([]Job, error) {
	jobs, err := fetchPlatformJobs(ctx, careerURL, platform, board, maxPages, locations)
	if errors.Is(err, ErrUnsupportedPlatform) {
		if found := jsonLDJobs(ctx, careerURL); len(found) > 0 {
			return found, nil
		}
	}
	if err != nil && firecrawlMayHelp(err) && platform == "" && ctx.Err() == nil && firecrawlEnabled() && !isBackground(ctx) {
		found, fcErr := firecrawlJobs(ctx, careerURL)
		if fcErr == nil {
			return found, nil
		}
		if ctx.Err() != nil { // still being read: not proof the site is unreadable
			return nil, fcErr
		}
	}
	return jobs, err
}

// firecrawlMayHelp reports whether a page we failed to read is worth paying
// Firecrawl for.
func firecrawlMayHelp(err error) bool {
	var noSuchHost *net.DNSError
	switch {
	case errors.Is(err, ErrRateLimited): // from a platform we can read, so worth waiting for instead
		return false
	case errors.Is(err, ErrPrivateAddress): // must not be passed on
		return false
	case errors.As(err, &noSuchHost): // Firecrawl can't find it either
		return false
	}
	return true
}

func fetchPlatformJobs(ctx context.Context, careerURL, platform, board string, maxPages int, locations []string) ([]Job, error) {
	if platform == "" {
		detected := Detect(ctx, careerURL)
		platform = detected.Platform
		if board == "" {
			board = detected.Board
		}
	}

	// A recipe from the database wins over the Go reader for the same platform.
	if r, ok := recipeFor(platform); ok {
		return FetchRecipeJobs(ctx, r, careerURL, board, maxPages)
	}

	switch platform {
	case PlatformGreenhouse:
		return FetchGreenhouseJobs(ctx, board)
	case PlatformLever:
		return FetchLeverJobs(ctx, board)
	case PlatformAshby:
		return FetchAshbyJobs(ctx, board)
	case PlatformSmartRecruiters:
		return FetchSmartRecruitersJobs(ctx, board, maxPages)
	case PlatformWorkable:
		return FetchWorkableJobs(ctx, board)
	case PlatformRecruitee:
		return FetchRecruiteeJobs(ctx, board)
	case PlatformBeeSite:
		return FetchBeeSiteJobs(ctx, board, maxPages)
	case PlatformSpire2Grow:
		return FetchSpire2GrowJobs(ctx, board, careerURL, maxPages)
	case PlatformWorkday:
		workdayURL := careerURL
		if board != "" {
			workdayURL = board
		}
		return FetchWorkdayJobs(ctx, workdayURL, maxPages, locations...)
	case PlatformTalentBrew, "":
		return FetchTalentBrewJobs(ctx, careerURL, maxPages)
	default:
		return nil, &UnsupportedPlatformError{Platform: platform}
	}
}
