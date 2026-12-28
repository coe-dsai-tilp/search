package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// finder is the Store, or a stand-in for the tests.
type finder interface {
	Search(ctx context.Context, grants []Grant, q string, vector []float32, run string, limit int) (Found, error)
}

// Server answers the searches.
type Server struct {
	cfg   Config
	core  *Core
	embed *Embedder
	store finder
	log   *slog.Logger
	limit *limiter
	mux   *http.ServeMux
}

// NewServer puts the parts together.
func NewServer(cfg Config, core *Core, embed *Embedder, store finder, log *slog.Logger) http.Handler {
	s := &Server{cfg: cfg, core: core, embed: embed, store: store, log: log, limit: newLimiter(cfg.RateLimit), mux: http.NewServeMux()}
	s.mux.HandleFunc("POST /api/v1/search", s.search)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	return s
}

type ctxKey struct{}

func requestID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

// ServeHTTP adds what every answer has. The log has no question, token or name in it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := r.Header.Get("X-Request-Id")
	if !requestIDPattern.MatchString(id) {
		id = newRequestID()
	}
	r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, id))
	h := w.Header()
	h.Set("X-Request-Id", id)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	rec := &recorder{ResponseWriter: w}
	defer func() {
		if v := recover(); v != nil {
			s.log.Error("panic", "request_id", id, "panic", v, "stack", string(debug.Stack()))
			if rec.status == 0 {
				s.fail(rec, r, errors.New("panic"))
			}
		}
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", max(rec.status, 200),
			"ms", time.Since(start).Milliseconds(), "request_id", id)
	}()
	s.mux.ServeHTTP(rec, r)
}

// fail tells the caller about a problem. What was not foreseen is logged, not told.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var p *Problem
	var down unavailable
	switch {
	case errors.As(err, &p):
	case errors.As(err, &down):
		s.log.Warn("core gave no answer", "request_id", requestID(r.Context()), "err", err)
		p = coreUnavailable()
	default:
		s.log.Error("search failed", "request_id", requestID(r.Context()), "err", err)
		p = &Problem{Type: "internal", Status: 500, Title: "Internal error"}
	}
	s.writeProblem(w, r, p)
}

type question struct {
	q     string
	run   string
	limit int
}

const (
	maxBody     = 16 << 10
	maxQuestion = 500
)

// A Run is named by its uuid or its short form, such as a3f-0b2.
var runPattern = regexp.MustCompile(`^(?:[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}|[0-9a-z]{3}-[0-9a-z]{3})$`)

func readQuestion(r *http.Request) (question, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBody))
	if err != nil {
		return question{}, malformed("The body is too large or could not be read.")
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return question{}, &Problem{Type: "unsupported-media-type", Status: 415, Title: "Unsupported media type",
			Detail: "Send Content-Type application/json."}
	}
	var in struct {
		Filter struct {
			Q   *string `json:"q"`
			Run *string `json:"run"`
		} `json:"filter"`
		Limit *int `json:"limit"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return question{}, invalid("/"+strings.ReplaceAll(te.Field, ".", "/"), "This has the wrong type.")
		}
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return question{}, invalid("/"+strings.Trim(name, `"`), "Unknown field.")
		}
		return question{}, malformed("The body is not valid JSON.")
	}
	if _, err := dec.Token(); err != io.EOF {
		return question{}, malformed("The body holds more than one JSON value.")
	}

	out := question{limit: 10}
	if in.Filter.Q != nil {
		out.q = strings.TrimSpace(*in.Filter.Q)
	}
	switch {
	case out.q == "":
		return question{}, invalid("/filter/q", "Write what to search for.")
	case utf8.RuneCountInString(out.q) > maxQuestion:
		return question{}, invalid("/filter/q", "At most 500 characters.")
	case strings.ContainsRune(out.q, 0):
		return question{}, invalid("/filter/q", "This has a character that is not allowed.")
	}
	if in.Filter.Run != nil {
		if out.run = *in.Filter.Run; !runPattern.MatchString(out.run) {
			return question{}, invalid("/filter/run", "A run is an id, or a short form like a3f-0b2.")
		}
	}
	if in.Limit != nil {
		if out.limit = *in.Limit; out.limit < 1 || out.limit > 20 {
			return question{}, invalid("/limit", "1 to 20.")
		}
	}
	return out, nil
}

// bearer returns the caller's token, or "" for a visitor. A header that is not a
// bearer token is refused, so nobody becomes a visitor by mistake.
func bearer(r *http.Request) (string, error) {
	all := r.Header.Values("Authorization")
	if len(all) == 0 {
		return "", nil
	}
	scheme, token, _ := strings.Cut(all[0], " ")
	token = strings.TrimSpace(token)
	if len(all) > 1 || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", unauthenticated()
	}
	return token, nil
}

// Result is one lesson of the answer.
type Result struct {
	Course  json.RawMessage `json:"course"`
	Run     runRef          `json:"run"`
	ItemID  string          `json:"item_id"`
	Title   string          `json:"title"`
	Kind    string          `json:"kind"`
	Read    json.RawMessage `json:"read"`
	Matches []Match         `json:"matches"`
}

type runRef struct {
	ID    string `json:"id"`
	Short string `json:"short"`
	Name  string `json:"name"`
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	if retry := s.limit.over(clientIP(r, s.cfg.ClientIPHeader), time.Now()); retry != "" {
		w.Header().Set("Retry-After", retry)
		s.writeProblem(w, r, &Problem{Type: "rate-limited", Status: 429, Title: "Too many requests",
			Detail: "Try again after the indicated delay."})
		return
	}
	items, err := s.answer(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := json.Marshal(map[string]any{"items": items, "next_cursor": nil})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(append(b, '\n'))
}

func (s *Server) answer(r *http.Request) ([]Result, error) {
	ctx := r.Context()
	token, err := bearer(r)
	if err != nil {
		return nil, err
	}
	in, err := readQuestion(r)
	if err != nil {
		return nil, err
	}

	// The question goes to the model while Core is asked. Neither needs the other.
	type embedded struct {
		vector []float32
		err    error
	}
	ectx, cancel := context.WithCancel(ctx)
	defer cancel()
	model := make(chan embedded, 1)
	go func() {
		v, err := s.embed.Embed(ectx, in.q)
		model <- embedded{v, err}
	}()

	var grants []Grant
	if token != "" {
		if grants, err = s.core.Permissions(ctx, token); err != nil {
			return nil, err
		}
	}
	only := ""
	if in.run != "" {
		run, err := s.core.Run(ctx, token, in.run)
		if errors.Is(err, errNotFound) {
			return []Result{}, nil
		}
		if err != nil {
			return nil, err
		}
		only = run.ID
	}

	e := <-model
	if e.err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Search still works by keyword. Who may see what does not depend on the model.
		s.log.Warn("the language model gave no answer, searching by keyword only",
			"request_id", requestID(ctx), "err", e.err)
	}
	found, err := s.store.Search(ctx, grants, in.q, e.vector, only, firstHits)
	if err != nil {
		return nil, err
	}
	runs := map[string]checked{}
	items, err := s.confirm(ctx, token, merge(found.ByVector, found.ByKeyword), in.limit, runs)
	if err != nil || len(items) == in.limit || !found.More {
		return items, err
	}

	// Core dropped some, or a few lessons took all the places. Look once more, further.
	lctx, stop := context.WithTimeout(ctx, longerTimeout)
	defer stop()
	found, err = s.store.Search(lctx, grants, in.q, e.vector, only, mostHits)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// What was found before is right, only fewer than asked for.
		s.log.Warn("the longer search failed, answering with the first one", "request_id", requestID(ctx), "err", err)
		return items, nil
	}
	more, err := s.confirm(ctx, token, merge(found.ByVector, found.ByKeyword), in.limit, runs)
	if err != nil {
		return nil, err
	}
	if len(more) > len(items) {
		return more, nil
	}
	return items, nil
}

// longerTimeout is for the second search only. There is an answer already, which must
// not be lost by waiting.
const longerTimeout = 3 * time.Second

// checked is what Core says about one Run, now and for this caller.
type checked struct {
	run      *Run
	readable map[string]Item
	err      error
}

func (s *Server) check(ctx context.Context, token, runID string) checked {
	run, err := s.core.Run(ctx, token, runID)
	if err == nil {
		var items map[string]Item
		if items, err = s.core.Readable(ctx, token, runID); err == nil {
			return checked{run: run, readable: items}
		}
	}
	if errors.Is(err, errNotFound) {
		return checked{}
	}
	return checked{err: err}
}

const atOnce = 8

// confirm asks Core about each lesson, best first, until there are enough. Search's
// own copy may be old. A lesson goes out only if Core lets this caller read it now.
// runs holds the answers of Core during one request, so that no Run is asked about twice.
func (s *Server) confirm(ctx context.Context, token string, found []lesson, limit int, runs map[string]checked) ([]Result, error) {
	out := []Result{}
	for i, l := range found {
		if len(out) == limit {
			break
		}
		if _, ok := runs[l.runID]; !ok {
			// This Run and the next ones, together.
			var next []string
			for _, n := range found[i:] {
				if _, ok := runs[n.runID]; !ok {
					runs[n.runID] = checked{}
					if next = append(next, n.runID); len(next) == atOnce {
						break
					}
				}
			}
			answers := make([]checked, len(next))
			var wg sync.WaitGroup
			for j, id := range next {
				wg.Go(func() { answers[j] = s.check(ctx, token, id) })
			}
			wg.Wait()
			for j, id := range next {
				if answers[j].err != nil {
					return nil, answers[j].err
				}
				runs[id] = answers[j]
			}
		}
		c := runs[l.runID]
		if c.run == nil || c.run.CurrentRev == nil || *c.run.CurrentRev != l.revNo {
			continue
		}
		it, ok := c.readable[l.itemID]
		if !ok {
			continue
		}
		out = append(out, Result{Course: c.run.Course, Run: runRef{c.run.ID, c.run.Short, c.run.Name},
			ItemID: it.ItemID, Title: it.Title, Kind: it.Kind, Read: it.Read, Matches: l.matches})
	}
	return out, nil
}
