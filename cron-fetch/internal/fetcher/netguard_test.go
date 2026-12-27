package fetcher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// The other tests' career sites run on this machine.
func TestMain(m *testing.M) {
	AllowPrivateAddresses(true)
	os.Exit(m.Run())
}

func TestIsPublic(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8":                true,
		"172.32.0.1":             true, // just past 172.16.0.0/12
		"100.128.0.1":            true, // just past 100.64.0.0/10
		"2606:4700::1111":        true,
		"::ffff:8.8.8.8":         true,
		"127.0.0.1":              false,
		"10.0.0.5":               false,
		"172.16.0.1":             false,
		"192.168.1.1":            false,
		"169.254.169.254":        false, // cloud metadata
		"100.100.100.200":        false, // Alibaba Cloud metadata
		"0.0.0.0":                false,
		"0.1.2.3":                false,
		"224.0.0.1":              false,
		"255.255.255.255":        false,
		"::":                     false,
		"::1":                    false,
		"fe80::1":                false,
		"fd00:ec2::254":          false, // AWS metadata over IPv6
		"::ffff:127.0.0.1":       false,
		"::ffff:169.254.169.254": false,
		"64:ff9b::7f00:1":        false,
		"2002:7f00:1::":          false,
	} {
		if got := isPublic(netip.MustParseAddr(ip)); got != want {
			t.Errorf("isPublic(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestPrivateAddressesAreRefused(t *testing.T) {
	_, calls := fcFallback(t, 200, fcOneJob, time.Hour, nil)
	hits := 0
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer inside.Close()
	AllowPrivateAddresses(false)
	defer AllowPrivateAddresses(true)

	port := inside.URL[strings.LastIndex(inside.URL, ":"):]
	for _, link := range []string{
		inside.URL,
		"http://localhost" + port, // a name that leads inside
		"http://[::ffff:127.0.0.1]" + port,
	} {
		jobs, err := FetchJobs(context.Background(), link, "", "", 1)
		if err == nil || len(jobs) != 0 {
			t.Errorf("%s: jobs=%v err=%v, want an error", link, jobs, err)
		}
		if !errors.Is(err, ErrPrivateAddress) {
			t.Errorf("%s: err = %v, want ErrPrivateAddress", link, err)
		}
		if strings.Contains(link, "localhost") && strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("error tells where the name leads: %v", err)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests reached the private server", hits)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("%d private links were passed to Firecrawl", n)
	}
}

func TestFirecrawlMayHelp(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{ErrUnsupportedPlatform, true},
		{errors.New("career page returned status 403"), true},
		{fmt.Errorf("page 1: %w", ErrRateLimited), false},
		{fmt.Errorf("fetching: %w", ErrPrivateAddress), false},
		{fmt.Errorf("fetching: %w", &net.DNSError{Err: "no such host", IsNotFound: true}), false},
	} {
		if got := firecrawlMayHelp(tt.err); got != tt.want {
			t.Errorf("firecrawlMayHelp(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

// A site we may open must not be able to send us inside.
func TestRedirectToPrivateAddressIsRefused(t *testing.T) {
	hits := 0
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer inside.Close()
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		AllowPrivateAddresses(false) // only the first connection is let through
		http.Redirect(w, r, inside.URL, http.StatusFound)
	}))
	defer outside.Close()
	defer AllowPrivateAddresses(true)

	resp, err := get(context.Background(), outside.URL, false)
	if err == nil {
		resp.Body.Close()
	}
	if !errors.Is(err, ErrPrivateAddress) || hits != 0 {
		t.Errorf("err = %v, hits = %d; want ErrPrivateAddress and no request", err, hits)
	}
}
