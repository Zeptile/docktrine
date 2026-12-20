package handlers

import (
	"testing"
	"time"
)

func TestAcceptUntil(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		req  AcceptRiskRequest
		want time.Time
		err  bool
	}{
		{AcceptRiskRequest{For: "30d"}, now.Add(30 * 24 * time.Hour), false},
		{AcceptRiskRequest{For: "1d12h"}, now.Add(36 * time.Hour), false},
		{AcceptRiskRequest{Until: "2027-01-31"}, time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC), false},
		{AcceptRiskRequest{Until: "2027-01-31T12:00:00Z"}, time.Date(2027, 1, 31, 12, 0, 0, 0, time.UTC), false},
		{AcceptRiskRequest{}, time.Time{}, true},
		{AcceptRiskRequest{For: "30d", Until: "2027-01-31"}, time.Time{}, true},
		{AcceptRiskRequest{Until: "2026-12-01"}, time.Time{}, true},
		{AcceptRiskRequest{For: "400d"}, time.Time{}, true},
		{AcceptRiskRequest{For: "soon"}, time.Time{}, true},
		{AcceptRiskRequest{For: "0d"}, time.Time{}, true},
	} {
		got, err := acceptUntil(c.req, now)
		if (err != nil) != c.err || (!c.err && !got.Equal(c.want)) {
			t.Errorf("acceptUntil(%+v) = %v, %v; want %v (error %v)", c.req, got, err, c.want, c.err)
		}
	}
	for _, id := range []string{"CVE-2021-44228", "GHSA-jfh8-c2jp-5v3q", "GO-2024-1234"} {
		if !vulnIDPattern.MatchString(id) {
			t.Errorf("%s should be a vulnerability ID", id)
		}
	}
	for _, id := range []string{"", "CVE", "x y", "../etc"} {
		if vulnIDPattern.MatchString(id) {
			t.Errorf("%q shouldn't be a vulnerability ID", id)
		}
	}
}
