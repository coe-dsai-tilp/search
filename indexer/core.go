package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxAnswer is far more than the settings of all Runs need.
const maxAnswer = 32 << 20

// Gate is what Core says about who may open a lesson. The flags are pointers, so
// that a missing "hidden" is an error and not a lesson that everyone sees.
type Gate struct {
	ItemID string `json:"item_id"`
	Flags  struct {
		Teaser  *bool `json:"teaser"`
		Preview *bool `json:"preview"`
		Hidden  *bool `json:"hidden"`
	} `json:"flags"`
	StartsAt *time.Time `json:"starts_at"`
}

// fetchSettings asks Core for the settings of every Run.
func fetchSettings(ctx context.Context, coreURL, token string) (SettingsFile, error) {
	return askCore(ctx, coreURL, token, "")
}

// fetchLessons asks Core for one Run, with the lessons of its current revision.
func fetchLessons(ctx context.Context, coreURL, token, runID string) (Settings, error) {
	f, err := askCore(ctx, coreURL, token, "?"+url.Values{"ids": {runID}, "items": {"true"}}.Encode())
	if err != nil {
		return Settings{}, err
	}
	if len(f.Runs) == 0 {
		return Settings{}, fmt.Errorf("core has no run %s", runID)
	}
	if len(f.Runs) > 1 || !strings.EqualFold(f.Runs[0].RunID, runID) {
		return Settings{}, fmt.Errorf("core: the answer is not about run %s", runID)
	}
	return f.Runs[0], nil
}

// askCore calls GET /internal/runs/settings with the credential of search.
func askCore(ctx context.Context, coreURL, token, query string) (SettingsFile, error) {
	var f SettingsFile
	u, err := url.Parse(coreURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return f, errors.New("CORE_URL is not an http address")
	}
	if token == "" {
		return f, errors.New("CORE_TOKEN is not set")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(coreURL, "/")+"/internal/runs/settings"+query, nil)
	if err != nil {
		return f, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// The credential goes to Core only, so a redirect is not followed.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return f, fmt.Errorf("core: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return f, fmt.Errorf("core answered %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return f, fmt.Errorf("core: %w", err)
	}
	if len(b) > maxAnswer {
		return f, errors.New("core: the answer is too long")
	}
	// Unlike in a file, a field that is not known is fine: Core may add some.
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("core: %w", err)
	}
	if f.Runs == nil {
		return f, errors.New("core: the answer has no runs")
	}
	if err := f.check(); err != nil {
		return f, fmt.Errorf("core: %w", err)
	}
	return f, nil
}

// useCore gives the lessons Core's flags and start times, in place of those in
// the file. It returns the lessons that Core has and the file does not.
func (l *Lessons) useCore(s Settings) (left []string, err error) {
	if s.CurrentRev == nil {
		return nil, fmt.Errorf("run %s has no current revision in Core", l.RunID)
	}
	if *s.CurrentRev != l.RevNo {
		return nil, fmt.Errorf("this is revision %d, and Core's current one is %d", l.RevNo, *s.CurrentRev)
	}
	gates := map[string]Gate{}
	for _, g := range s.Items {
		if g.Flags.Teaser == nil || g.Flags.Preview == nil || g.Flags.Hidden == nil {
			return nil, fmt.Errorf("core: item %q: a flag is missing", g.ItemID)
		}
		gates[g.ItemID] = g
	}
	for i := range l.Items {
		it := &l.Items[i]
		g, ok := gates[it.ItemID]
		if !ok {
			return nil, fmt.Errorf("item %s is not in Core's revision %d", it.ItemID, l.RevNo)
		}
		it.Flags.Teaser, it.Flags.Preview, it.Flags.Hidden = *g.Flags.Teaser, *g.Flags.Preview, *g.Flags.Hidden
		it.StartsAt = g.StartsAt
		delete(gates, it.ItemID)
	}
	for _, g := range s.Items {
		if _, ok := gates[g.ItemID]; ok {
			left = append(left, g.ItemID)
		}
	}
	return left, nil
}
