package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kv13b/Crontfetch/internal/fetcher"
)

func TestReadWarning(t *testing.T) {
	pages := map[string]string{
		"/teamtailor": `<a href="https://acme.teamtailor.com/jobs">Jobs</a>`,
		"/plain":      `<html>Welcome</html>`,
		"/jsonld":     `<script type="application/ld+json">{"@type":"JobPosting","title":"Engineer","url":"/jobs/1"}</script>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(page))
	}))
	defer srv.Close()

	host := siteHost(srv.URL) // 127.0.0.1
	tests := []struct {
		name, platform, path string
		want                 string // "" or a word the warning must contain
		site                 string // the unknown system to record, if any
	}{
		{"known vendor we can't read", "", "/teamtailor", "teamtailor", "teamtailor"},
		{"nothing recognised", "", "/plain", "couldn't find jobs", host},
		{"jobs found via JSON-LD", "", "/jsonld", "", ""},
		{"platform already detected", "greenhouse", "/plain", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, site := readWarning(context.Background(), companyFields{CareerURL: srv.URL + tt.path, Platform: tt.platform})
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("readWarning() = %q, want one containing %q", got, tt.want)
			}
			if site != tt.site {
				t.Errorf("site = %q, want %q", site, tt.site)
			}
		})
	}

	// A private address is refused, and isn't a site to add support for.
	private := httptest.NewServer(srv.Config.Handler) // new, as open connections aren't checked again
	defer private.Close()
	fetcher.AllowPrivateAddresses(false)
	if got, site := readWarning(context.Background(), companyFields{CareerURL: private.URL + "/jsonld"}); !strings.Contains(got, "private network address") || site != "" {
		t.Errorf("private address: warning %q, recorded %q", got, site)
	}
	fetcher.AllowPrivateAddresses(true)

	// A site that's down may work later, so it isn't flagged or recorded.
	srv.Close()
	if got, site := readWarning(context.Background(), companyFields{CareerURL: srv.URL + "/plain"}); got != "" || site != "" {
		t.Errorf("unreachable site warned: %q, recorded %q", got, site)
	}
}

func TestSiteHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://WWW.Acme.com/careers?x=1": "acme.com",
		"https://jobs.acme.co.uk/":         "jobs.acme.co.uk",
		"not a url %%":                     "",
	} {
		if got := siteHost(in); got != want {
			t.Errorf("siteHost(%q) = %q, want %q", in, got, want)
		}
	}
}
