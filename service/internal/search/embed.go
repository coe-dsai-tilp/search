package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// Dimensions is the size of a vector in the search database.
const Dimensions = 1024

// Embedder turns a question into a vector. It speaks the embeddings call of OpenAI,
// which most model servers offer, so the model can change without a change here.
type Embedder struct {
	url, key, model string
	timeout         time.Duration
	client          *http.Client
}

// NewEmbedder makes the client.
func NewEmbedder(cfg Config) *Embedder {
	return &Embedder{url: cfg.EmbedURL, key: cfg.EmbedKey, model: cfg.ModelID, timeout: cfg.EmbedTimeout,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Embed returns the vector of one text.
func (e *Embedder) Embed(ctx context.Context, text string) ([]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{"model": e.model, "input": []string{text}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.key != "" {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	res, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the model answered with status %d", res.StatusCode)
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("the answer of the model: %w", err)
	}
	if len(out.Data) != 1 || len(out.Data[0].Embedding) != Dimensions {
		return nil, fmt.Errorf("the model did not give one vector of %d numbers", Dimensions)
	}
	v := out.Data[0].Embedding
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsInf(sum, 0) || math.IsNaN(sum) {
		return nil, fmt.Errorf("the model gave an empty vector")
	}
	return v, nil
}

// StandInVector is the vector of the stand-in: each word counts at a place of its own.
func StandInVector(text string) []float32 {
	v := make([]float32, Dimensions)
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
	if len(words) == 0 {
		words = []string{text}
	}
	for _, w := range words {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%Dimensions]++
	}
	return v
}

// StandIn answers like an embeddings server, with StandInVector. For tests and local
// work only.
func StandIn() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&in) != nil || len(in.Input) == 0 {
			http.Error(w, "input is missing", http.StatusBadRequest)
			return
		}
		type row struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		data := make([]row, len(in.Input))
		for i, t := range in.Input {
			data[i] = row{i, StandInVector(t)}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
}
