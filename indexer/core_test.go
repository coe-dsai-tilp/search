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

// answer is what Core says about the sample Run. The lesson "one" is a teaser
// with a start time, "two" is hidden, and "three" is not in the file.
const answer = `{"checked_at": "2026-12-26T10:00:00.123456+05:30", "new_field": 1, "runs": [{
	"run_id": "` + runID + `", "course_id": "` + courseID + `", "org_id": "` + orgID + `",
	"status": "running", "access_mode": "closed", "access_audience": null, "starts_at": null, "current_rev": 1,
	"items": [
		{"item_id": "one", "flags": {"teaser": true, "preview": false, "hidden": false}, "starts_at": "2027-02-01T10:00:00+05:30"},
		{"item_id": "two", "flags": {"teaser": false, "preview": false, "hidden": true}, "starts_at": null},
		{"item_id": "three", "flags": {"teaser": false, "preview": true, "hidden": false}, "starts_at": null}]}]}`

// Core decides who may open a lesson, whatever the file says.
func TestUseCore(t *testing.T) {
	ask := func(body string) (Lessons, []string, error) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			want(t, "request", r.URL.String(), "/internal/runs/settings?ids="+runID+"&items=true")
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		s, err := fetchLessons(t.Context(), srv.URL, "secret", runID)
		if err != nil {
			t.Fatal(err)
		}
		l := sample(1)
		l.Items[0].Flags.Hidden = true
		l.Items[1].Flags.Hidden = false
		left, err := l.useCore(s)
		return l, left, err
	}
	l, left, err := ask(answer)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "left", strings.Join(left, " "), "three")
	one, two := l.Items[0], l.Items[1]
	if !one.Flags.Teaser || one.Flags.Hidden || one.StartsAt == nil || one.StartsAt.Unix() != 1801456200 {
		t.Errorf("one: %+v %v", one.Flags, one.StartsAt)
	}
	if !two.Flags.Hidden || two.StartsAt != nil {
		t.Errorf("two: %+v %v", two.Flags, two.StartsAt)
	}

	for name, change := range map[string][2]string{
		"another revision": {`"current_rev": 1`, `"current_rev": 2`},
		"no revision":      {`"current_rev": 1`, `"current_rev": null`},
		"no hidden":        {`"hidden": true`, `"hiden": true`},
		"unknown lesson":   {`"item_id": "two"`, `"item_id": "2"`},
		"no lessons":       {`"items"`, `"lessons"`},
	} {
		body := strings.Replace(answer, change[0], change[1], 1)
		if body == answer {
			t.Fatalf("%s: nothing changed", name)
		}
		if _, _, err := ask(body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFetchLessonsOfTheRightRun(t *testing.T) {
	for name, body := range map[string]string{
		"unknown run": `{"checked_at": "2026-12-26T10:00:00Z", "runs": []}`,
		"another run": strings.Replace(answer, runID, otherID, 1),
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		if _, err := fetchLessons(t.Context(), srv.URL, "secret", runID); err == nil {
			t.Errorf("%s: accepted", name)
		}
		srv.Close()
	}
}
