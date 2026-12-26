// Package embed turns text into vectors. The indexer and the search service
// must both use it: a vector made by one model means nothing to another.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The model. ID and Version are stored with every index, and search_by_vector()
// and search_by_keyword() take them, so vectors of two models never mix.
// Version is the start of the digest that Ollama gives the model.
const (
	ID      = "bge-m3"
	Version = "790764642607"
	// Dim is the size of search_chunk.embedding in pgdb.
	Dim = 1024
)

// DefaultURL is where Ollama listens on one's own computer.
const DefaultURL = "http://127.0.0.1:11434"

// Client calls an Ollama server.
type Client struct {
	URL  string
	HTTP *http.Client
}

// New returns a Client for the server at url, or at DefaultURL if it is empty.
func New(url string) *Client {
	if url == "" {
		url = DefaultURL
	}
	return &Client{URL: strings.TrimRight(url, "/"), HTTP: &http.Client{Timeout: 2 * time.Minute}}
}

// Check returns an error unless the server has exactly the model named above.
// Call it once at the start of a program.
func (c *Client) Check(ctx context.Context) error {
	var out struct {
		Models []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"models"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/tags", nil, &out); err != nil {
		return err
	}
	for _, m := range out.Models {
		if m.Name != ID && m.Name != ID+":latest" {
			continue
		}
		if !strings.HasPrefix(strings.TrimPrefix(m.Digest, "sha256:"), Version) {
			return fmt.Errorf("embed: the server has %s with digest %.12s, want %s", ID, m.Digest, Version)
		}
		return nil
	}
	return fmt.Errorf("embed: the server does not have %s. Run: ollama pull %s", ID, ID)
}

// Texts returns one vector of length 1 for each text, in the same order. A
// question and a lesson are embedded in the same way. A text that is too long
// for the model is an error, not cut short.
func (c *Client) Texts(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	in := map[string]any{"model": ID, "input": texts, "truncate": false}
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/embed", in, &out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embed: %d vectors for %d texts", len(out.Embeddings), len(texts))
	}
	for i, v := range out.Embeddings {
		if len(v) != Dim {
			return nil, fmt.Errorf("embed: a vector of %d numbers, want %d", len(v), Dim)
		}
		var sum float64
		for _, x := range v {
			sum += float64(x) * float64(x)
		}
		n := math.Sqrt(sum)
		if n == 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, fmt.Errorf("embed: text %d has no usable vector", i)
		}
		for j := range v {
			v[j] = float32(float64(v[j]) / n)
		}
	}
	return out.Embeddings, nil
}

// Literal writes a vector the way pgvector reads it, for a $1::vector argument.
func Literal(v []float32) string {
	b := make([]byte, 0, len(v)*12)
	b = append(b, '[')
	for i, x := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendFloat(b, float64(x), 'g', -1, 32)
	}
	return string(append(b, ']'))
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("embed: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("embed: %s answered %d: %s", path, res.StatusCode, bytes.TrimSpace(msg))
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("embed: %s: %w", path, err)
	}
	return nil
}
