package handlers

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kv13b/Crontfetch/internal/geo"
	"github.com/kv13b/Crontfetch/internal/models"
)

type fakeGeocoder struct{}

func (fakeGeocoder) Geocode(_ context.Context, address string) (geo.Place, error) {
	switch address {
	case "Udupi":
		return geo.Place{Lat: 13.2, Lng: 74.99, Name: "Udupi, Karnataka, India"}, nil
	case "nowhere":
		return geo.Place{}, geo.ErrNotFound
	}
	return geo.Place{}, errors.New("down")
}

func TestGeocode(t *testing.T) {
	for _, tt := range []struct {
		address string
		status  int
		want    string
	}{
		{" Udupi ", 200, `{"lat":13.2,"lng":74.99,"name":"Udupi, Karnataka, India"}`},
		{"nowhere", 400, "couldn't find that address"},
		{"  ", 400, "address is required"},
		{"Mysuru", 502, "address lookup failed"},
	} {
		rec := httptest.NewRecorder()
		Geocode(fakeGeocoder{})(rec, httptest.NewRequest("GET", "/geocode?address="+url.QueryEscape(tt.address), nil))
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%q: status %d, body %s; want %d, %s", tt.address, rec.Code, rec.Body, tt.status, tt.want)
		}
	}
}

func TestFilterNearby(t *testing.T) {
	ptr := func(f float64) *float64 { return &f }
	companies := []models.Company{
		{Name: "far", Lat: ptr(28.6139), Lng: ptr(77.2090)},    // Delhi
		{Name: "close", Lat: ptr(12.9756), Lng: ptr(77.6066)},  // MG Road, ~1.4 km
		{Name: "medium", Lat: ptr(12.9352), Lng: ptr(77.6245)}, // Koramangala, ~5 km
		{Name: "no location"},
	}

	got := filterNearby(companies, 12.9716, 77.5946, 10)

	if len(got) != 2 || got[0].Name != "close" || got[1].Name != "medium" {
		names := []string{}
		for _, c := range got {
			names = append(names, c.Name)
		}
		t.Fatalf("filterNearby() = %v, want [close medium]", names)
	}
	if got[0].DistanceKm <= 0 || got[0].DistanceKm >= got[1].DistanceKm {
		t.Errorf("distances not sorted ascending: %.2f, %.2f", got[0].DistanceKm, got[1].DistanceKm)
	}
}
