package handlers

import (
	"os"
	"testing"

	"github.com/kv13b/Crontfetch/internal/fetcher"
)

// The tests' career sites run on this machine.
func TestMain(m *testing.M) {
	fetcher.AllowPrivateAddresses(true)
	os.Exit(m.Run())
}
