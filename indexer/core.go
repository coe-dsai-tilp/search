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

// fetchSettings asks Core for the settings of every Run, with the credential of
// search: GET /internal/runs/settings.
func fetchSettings(ctx context.Context, coreURL, token string) (SettingsFile, error) {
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
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(coreURL, "/")+"/internal/runs/settings", nil)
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
