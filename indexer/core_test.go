package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchSettings(t *testing.T) {
	const run = `{"run_id": "11111111-1111-4111-8111-111111111111", "course_id": "22222222-2222-4222-8222-222222222222",
		"org_id": "33333333-3333-4333-8333-333333333333", "status": "suspended", "access_mode": "open",
		"access_audience": null, "starts_at": "2026-12-01T10:00:00+05:30", "current_rev": 2, "something_new": 1}`
	good := `{"checked_at": "2026-12-26T23:00:00.123456+05:30", "runs": [` + run + `]}`
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { stolen = true }))
	defer other.Close()

	for _, c := range []struct{ name, token, body, want string }{
		{"good", "secret", good, ""},
		{"no runs yet", "secret", `{"checked_at": "2026-12-26T23:00:00+05:30", "runs": []}`, ""},
		{"wrong token", "wrong", good, "401"},
		{"no token", "", good, "CORE_TOKEN"},
		{"no time", "secret", `{"runs": []}`, "checked_at"},
		{"no runs", "secret", `{"checked_at": "2026-12-26T23:00:00+05:30"}`, "no runs"},
		{"no status", "secret", strings.Replace(good, `"suspended"`, `""`, 1), "status"},
		{"not JSON", "secret", `<html>`, "core:"},
		{"redirect", "secret", "redirect", "302"},
	} {
		t.Run(c.name, func(t *testing.T) {
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.String() != "/internal/runs/settings":
					w.WriteHeader(404)
				case r.Header.Get("Authorization") != "Bearer secret":
					w.WriteHeader(401)
				case c.body == "redirect":
					http.Redirect(w, r, other.URL, 302)
				default:
					_, _ = w.Write([]byte(c.body))
				}
			}))
			defer core.Close()
			f, err := fetchSettings(context.Background(), core.URL+"/", c.token)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if c.name == "good" && (len(f.Runs) != 1 || f.Runs[0].Status != "suspended" || *f.Runs[0].CurrentRev != 2 || f.CheckedAt.Nanosecond() != 123456000) {
					t.Fatalf("got %+v", f)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	if stolen {
		t.Fatal("the redirect was followed")
	}
	if _, err := fetchSettings(context.Background(), "core:8080", "secret"); err == nil {
		t.Fatal("an address without http was accepted")
	}
}
