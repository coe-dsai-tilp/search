// Package search answers POST /api/v1/search, as docs/api.md describes.
//
// It holds no permissions and decides none. Core says what the caller may do, the
// search database filters by that, and Core confirms every result before it is sent.
package search

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config is read from the environment. See service/README.md.
type Config struct {
	Addr           string
	DatabaseURL    string
	CoreURL        string // without /api/v1
	EmbedURL       string
	EmbedKey       string
	ModelID        string
	ModelVersion   string
	MaxDistance    float64
	RateLimit      int
	ClientIPHeader string
	CoreTimeout    time.Duration
	EmbedTimeout   time.Duration
	ProblemBase    string
}

// LoadConfig reads the settings, and names every one that is missing or wrong.
func LoadConfig(env func(string) string) (Config, error) {
	var errs []error
	or := func(key, def string) string {
		if v := strings.TrimSpace(env(key)); v != "" {
			return v
		}
		return def
	}
	need := func(key string) string {
		v := or(key, "")
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is missing", key))
		}
		return v
	}
	address := func(key string) string {
		v := need(key)
		if u, err := url.Parse(v); v != "" && (err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https")) {
			errs = append(errs, fmt.Errorf("%s is not an http address", key))
		}
		return strings.TrimRight(v, "/")
	}
	duration := func(key, def string) time.Duration {
		d, err := time.ParseDuration(or(key, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s is not a duration such as 3s", key))
		}
		return d
	}
	c := Config{
		Addr:           or("ADDR", ":8090"),
		DatabaseURL:    need("DATABASE_URL"),
		CoreURL:        address("CORE_URL"),
		EmbedURL:       address("EMBED_URL"),
		EmbedKey:       or("EMBED_KEY", ""),
		ModelID:        need("MODEL_ID"),
		ModelVersion:   need("MODEL_VERSION"),
		ClientIPHeader: or("CLIENT_IP_HEADER", ""),
		CoreTimeout:    duration("CORE_TIMEOUT", "3s"),
		// Long enough for a model server to load the model again after a quiet time.
		EmbedTimeout: duration("EMBED_TIMEOUT", "10s"),
		ProblemBase:  or("PROBLEM_BASE", "https://commons.example/problems/"),
	}
	var err error
	if c.MaxDistance, err = strconv.ParseFloat(or("MAX_DISTANCE", "1"), 64); err != nil || !(c.MaxDistance > 0 && c.MaxDistance <= 2) {
		errs = append(errs, errors.New("MAX_DISTANCE is not a number above 0 and up to 2"))
	}
	if c.RateLimit, err = strconv.Atoi(or("SEARCH_RATE_LIMIT", "60")); err != nil || c.RateLimit < 0 {
		errs = append(errs, errors.New("SEARCH_RATE_LIMIT is not a whole number"))
	}
	return c, errors.Join(errs...)
}
