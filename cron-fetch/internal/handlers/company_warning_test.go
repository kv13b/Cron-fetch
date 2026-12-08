package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

	tests := []struct {
		name, platform, path, want string // want: "" or a word the warning must contain
	}{
		{"known vendor we can't read", "", "/teamtailor", "teamtailor"},
		{"nothing recognised", "", "/plain", "couldn't find jobs"},
		{"jobs found via JSON-LD", "", "/jsonld", ""},
		{"platform already detected", "greenhouse", "/plain", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readWarning(context.Background(), companyFields{CareerURL: srv.URL + tt.path, Platform: tt.platform})
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Errorf("readWarning() = %q, want one containing %q", got, tt.want)
			}
		})
	}

	// A site that's down may work later, so it isn't flagged.
	srv.Close()
	if got := readWarning(context.Background(), companyFields{CareerURL: srv.URL + "/plain"}); got != "" {
		t.Errorf("unreachable site warned: %q", got)
	}
}
