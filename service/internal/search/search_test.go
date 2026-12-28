package search

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	orgA    = "00000000-0000-4000-8000-0000000000a1"
	courseA = "00000000-0000-4000-8000-0000000000b1"
	openRun = "00000000-0000-4000-8000-0000000000c1" // anyone may read it
	gated   = "00000000-0000-4000-8000-0000000000c2" // for its learners
	draft   = "00000000-0000-4000-8000-0000000000c3" // for its staff
)

// fakeCore answers as the API does. Tests change it to see what search does then.
type fakeCore struct {
	mu       sync.Mutex
	status   map[string]int             // an answer to give instead, by the start of the path
	perms    map[string]string          // by token
	runs     map[string]int             // current revision
	hidden   map[string]map[string]bool // token to runs that they cannot see
	denied   map[string]bool            // token|item that they cannot read
	extra    map[string][]string        // more lessons, by run
	delay    time.Duration
	seen     []string
	calls    atomic.Int32
	redirect string
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	f.seen = append(f.seen, token+" "+path)
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.redirect != "" {
		http.Redirect(w, r, f.redirect, http.StatusFound)
		return
	}
	problem := func(status int, kind string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"type":"https://commons.example/problems/%s","title":"%s"}`, kind, kind)
	}
	for prefix, status := range f.status {
		if strings.HasPrefix(path, prefix) {
			problem(status, "internal")
			return
		}
	}
	if token == "bad" {
		problem(401, "unauthenticated")
		return
	}
	if path == "/users/me/permissions" {
		if p, ok := f.perms[token]; ok {
			fmt.Fprint(w, p)
			return
		}
		fmt.Fprint(w, `{"items":[],"suspended":false}`)
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/runs/"), "/")
	id := parts[0]
	if id == "aaa-001" {
		id = openRun
	}
	rev, ok := f.runs[id]
	if !ok || f.hidden[token][id] {
		problem(404, "not-found")
		return
	}
	if len(parts) == 1 {
		fmt.Fprintf(w, `{"id":"%s","short":"aaa-001","name":"Run","current_rev":%d,"course":{"id":"%s","short":"c","code":"aaa","title":"Course"}}`, id, rev, courseA)
		return
	}
	names := slices.Clone(f.extra[id])
	for _, l := range lessons {
		if l.run == id {
			names = append(names, l.item)
		}
	}
	var items []string
	for _, n := range names {
		items = append(items, fmt.Sprintf(`{"item_id":"%s","title":"T %s","kind":"video","read":{"allowed":%t,"via":"public","href":"/x","expires_at":null}}`,
			n, n, !f.denied[token+"|"+n]))
	}
	fmt.Fprintf(w, `{"items":[%s]}`, strings.Join(items, ","))
}

var lessons = []struct{ run, item, text, flags, anchor string }{
	{openRun, "o-1", "aliasing happens when we sample a signal slowly", "", `{"t_start": 5, "t_end": 9}`},
	{openRun, "o-2", "matrices and vectors for beginners", "", `{"slide": 4}`},
	{openRun, "o-3", "aliasing answers for the examiner", "hidden", `{"slide": 1}`},
	{gated, "g-1", "aliasing in detail, for enrolled learners", "", `{"page_start": 2, "page_end": 3}`},
	{gated, "g-2", "aliasing teaser", "teaser", `{"slide": 2}`},
	{draft, "d-1", "aliasing in a draft", "", `{"slide": 3}`},
}

// setUp fills an empty search database, made with the migrations of pgdb.
// TEST_ADMIN_URL is its owner or a superuser, TEST_DATABASE_URL a member of search_app.
func setUp(t *testing.T) (*fakeCore, func(change func(*Config)) string) {
	t.Helper()
	admin, app := os.Getenv("TEST_ADMIN_URL"), os.Getenv("TEST_DATABASE_URL")
	if admin == "" || app == "" {
		t.Skip("TEST_ADMIN_URL and TEST_DATABASE_URL are not set")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	do := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	do(`TRUNCATE search_run, search_index, search_item, search_unit, search_chunk, search_passage`)
	for run, mode := range map[string]string{openRun: "open", gated: "gated", draft: "gated"} {
		status := "running"
		if run == draft {
			status = "draft"
		}
		do(`SELECT search_run_put($1,$2,$3,$4,$5,'all',now()-interval '1 day',1,now())`, run, courseA, orgA, status, mode)
		do(`INSERT INTO search_index (run_id,rev_no,embedding_model_id,embedding_model_version,status,finished_at) VALUES ($1,1,'m','1','succeeded',now())`, run)
	}
	for i, l := range lessons {
		do(`INSERT INTO search_item (run_id,rev_no,item_id,kind,hidden,teaser) VALUES ($1,1,$2,'video',$3,$4)`, l.run, l.item, l.flags == "hidden", l.flags == "teaser")
		do(`INSERT INTO search_unit (search_item_id,unit_no,modality,anchor,s3_key,generated_by) SELECT id,1,'video',$2,'k','{"model":"test"}' FROM search_item WHERE item_id=$1`, l.item, l.anchor)
		do(`INSERT INTO search_chunk (search_index_id,run_id,rev_no,search_item_id,search_unit_id,chunk_no,chunk_kind,anchor,chunk_text,embedding)
			SELECT x.id,x.run_id,1,i.id,u.id,$2,'chunk',$3,$4,$5::text::vector FROM search_item i JOIN search_index x USING (run_id) JOIN search_unit u ON u.search_item_id=i.id WHERE i.item_id=$1`,
			l.item, i, l.anchor, l.text, vectorText(StandInVector(l.text)))
	}
	f, cfg := newFakeCore(t)
	cfg.DatabaseURL = app
	return f, func(change func(*Config)) string {
		cfg := cfg
		if change != nil {
			change(&cfg)
		}
		store, err := OpenStore(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		return serve(t, cfg, store)
	}
}

// newFakeCore starts Core and the language model, and gives the settings to reach them.
func newFakeCore(t *testing.T) (*fakeCore, Config) {
	t.Helper()
	grant := func(p, typ, id string) string {
		return fmt.Sprintf(`{"items":[{"permission":"%s","scope":{"type":"%s","id":"%s"}}],"suspended":false}`, p, typ, id)
	}
	hideDraft := map[string]bool{draft: true}
	f := &fakeCore{
		status: map[string]int{}, runs: map[string]int{openRun: 1, gated: 1, draft: 1}, extra: map[string][]string{},
		perms: map[string]string{"learner": grant("content.read_enrolled", "run", gated), "staff": grant("run.write", "course", courseA),
			"paused": `{"items":[],"suspended":true}`},
		hidden: map[string]map[string]bool{"": hideDraft, "learner": hideDraft},
		denied: map[string]bool{"|g-1": true, "|o-3": true, "learner|o-3": true},
	}
	core := httptest.NewServer(f)
	model := httptest.NewServer(StandIn())
	t.Cleanup(core.Close)
	t.Cleanup(model.Close)
	return f, Config{CoreURL: core.URL, EmbedURL: model.URL, ModelID: "m", ModelVersion: "1",
		MaxDistance: 0.99, CoreTimeout: time.Second, EmbedTimeout: time.Second, ProblemBase: "p/"}
}

func serve(t *testing.T, cfg Config, store finder) string {
	srv := httptest.NewServer(NewServer(cfg, NewCore(cfg), NewEmbedder(cfg), store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	return srv.URL
}

type reply struct {
	Status int
	Type   string `json:"type"`
	Items  []Result
	header http.Header
	body   string
}

func (r reply) ids() string {
	var ids []string
	for _, i := range r.Items {
		ids = append(ids, i.ItemID)
	}
	slices.Sort(ids)
	return strings.Join(ids, " ")
}

func post(t *testing.T, url, token, body string) reply {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/api/v1/search", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := reply{header: res.Header, body: string(b)}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("not JSON: %s", b)
	}
	out.Status = res.StatusCode
	return out
}

func want(t *testing.T, what string, got, wanted any) {
	t.Helper()
	if got != wanted {
		t.Errorf("%s: got %v, wanted %v", what, got, wanted)
	}
}

const ask = `{"filter":{"q":"aliasing"}}`

func TestWhoFindsWhat(t *testing.T) {
	f, start := setUp(t)
	url := start(nil)
	want(t, "visitor", post(t, url, "", ask).ids(), "g-2 o-1")
	for _, s := range f.seen {
		if strings.Contains(s, "permissions") {
			t.Error("a visitor has no permissions to ask for")
		}
	}
	want(t, "signed in, not enrolled", post(t, url, "someone", ask).ids(), "g-2 o-1")
	want(t, "learner", post(t, url, "learner", ask).ids(), "g-1 g-2 o-1")
	want(t, "staff", post(t, url, "staff", ask).ids(), "d-1 g-1 g-2 o-1 o-3")

	r := post(t, url, "learner", `{"filter":{"q":"sample a signal slowly"},"limit":1}`)
	want(t, "limit", r.ids(), "o-1")
	want(t, "anchor", string(r.Items[0].Matches[0].Anchor), `{"t_end":9,"t_start":5}`)
	want(t, "title comes from Core", r.Items[0].Title, "T o-1")
	want(t, "not cached", r.header.Get("Cache-Control"), "no-store")
	want(t, "one run", post(t, url, "staff", `{"filter":{"q":"aliasing","run":"aaa-001"}}`).ids(), "o-1 o-3")
	none := post(t, url, "", `{"filter":{"q":"aliasing","run":"zzz-999"}}`)
	want(t, "no such run", none.body, `{"items":[],"next_cursor":null}`+"\n")
	want(t, "a run the caller cannot see", post(t, url, "", `{"filter":{"q":"aliasing","run":"`+draft+`"}}`).body, none.body)
	want(t, "nothing found", post(t, url, "", `{"filter":{"q":"xylophone"}}`).body, none.body)
}

func TestCoreHasTheLastWord(t *testing.T) {
	f, start := setUp(t)
	url := start(nil)
	f.runs[openRun] = 2
	want(t, "a new revision", post(t, url, "learner", ask).ids(), "g-1 g-2")
	f.runs[openRun] = 1
	f.hidden["learner"] = map[string]bool{gated: true, draft: true}
	want(t, "suspended, but not yet in search's copy", post(t, url, "learner", ask).ids(), "o-1")
	f.hidden["learner"] = nil
	f.denied["learner|g-1"] = true
	want(t, "not allowed any more", post(t, url, "learner", ask).ids(), "g-2 o-1")
}

func TestNoAnswerFromCoreMeansNoResults(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeCore){
		"permissions fail": func(f *fakeCore) { f.status["/users"] = 500 },
		"runs fail":        func(f *fakeCore) { f.status["/runs/"+openRun] = 500 },
		"items fail":       func(f *fakeCore) { f.status["/runs/"+gated+"/items"] = 502 },
		"not Core at all":  func(f *fakeCore) { f.status["/"] = 404 },
		"too slow":         func(f *fakeCore) { f.delay = 300 * time.Millisecond },
		"a redirect":       func(f *fakeCore) { f.redirect = "http://127.0.0.1:1/" },
		"odd permissions":  func(f *fakeCore) { f.perms["learner"] = `{}` },
		"a permission with no scope id": func(f *fakeCore) {
			f.perms["learner"] = `{"items":[{"permission":"run.write","scope":{"type":"run","id":null}}]}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, start := setUp(t)
			url := start(func(c *Config) { c.CoreTimeout = 150 * time.Millisecond })
			breakIt(f)
			r := post(t, url, "learner", ask)
			want(t, "status", r.Status, 503)
			want(t, "type", r.Type, "p/core-unavailable")
			want(t, "no results", strings.Contains(r.body, "items"), false)
			if !strings.Contains(name, "permission") {
				want(t, "visitor", post(t, url, "", ask).Status, 503)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	_, start := setUp(t)
	url := start(nil)
	want(t, "suspended user", post(t, url, "paused", ask).Type, "p/user-suspended")
	want(t, "bad token", post(t, url, "bad", ask).Type, "p/unauthenticated")
	for body, kind := range map[string]string{
		``: "malformed-request", `{`: "malformed-request", ask + ask: "malformed-request", `[]`: "validation",
		`{}`: "validation", `{"filter":{"q":" "}}`: "validation", `{"filter":{"q":5}}`: "validation",
		`{"filter":{"q":"a\u0000b"}}`: "validation", `{"filter":{"q":"a","x":1}}`: "validation",
		`{"filter":{"q":"` + strings.Repeat("é", 501) + `"}}`: "validation",
		`{"filter":{"q":"a","run":"../users/me"}}`:            "validation", `{"filter":{"q":"a","run":""}}`: "validation",
		`{"filter":{"q":"a"},"limit":0}`: "validation", `{"filter":{"q":"a"},"limit":21}`: "validation",
		`{"filter":{"q":"` + strings.Repeat("a", 20000) + `"}}`: "malformed-request",
	} {
		want(t, body[:min(len(body), 40)], post(t, url, "", body).Type, "p/"+kind)
	}
	for _, h := range []string{"Basic abc", "Bearer", "Bearer ", "learner"} {
		req, _ := http.NewRequest("POST", url+"/api/v1/search", strings.NewReader(ask))
		req.Header.Set("Authorization", h)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		want(t, "Authorization: "+h, res.StatusCode, 401)
	}
}

func TestOddQuestionsAreJustText(t *testing.T) {
	_, start := setUp(t)
	url := start(nil)
	for _, q := range []string{`' OR 1=1 --`, `"`, `-`, `or`, `aliasing -signal`, `%`, `\`, `:* & | !`, `संकेत`, "\u202e", `😀`, `<script>`} {
		b, _ := json.Marshal(map[string]any{"filter": map[string]string{"q": q}})
		r := post(t, url, "", string(b))
		want(t, q, r.Status, 200)
		if strings.Contains(r.ids(), "g-1") || strings.Contains(r.ids(), "d-1") || strings.Contains(r.ids(), "o-3") {
			t.Errorf("%q found %s", q, r.ids())
		}
	}
}

func TestNoModelStillFindsWords(t *testing.T) {
	_, start := setUp(t)
	url := start(func(c *Config) { c.EmbedURL = "http://127.0.0.1:1" })
	want(t, "keyword only", post(t, url, "learner", ask).ids(), "g-1 g-2 o-1")
}

// Many callers on few connections: nobody gets the permissions of another.
func TestPermissionsDoNotMix(t *testing.T) {
	_, start := setUp(t)
	url := start(func(c *Config) { c.DatabaseURL += "&pool_max_conns=2" })
	var wg sync.WaitGroup
	wanted := map[string]string{"": "g-2 o-1", "learner": "g-1 g-2 o-1", "staff": "d-1 g-1 g-2 o-1 o-3"}
	for range 40 {
		for token, ids := range wanted {
			wg.Go(func() {
				if got := post(t, url, token, ask).ids(); got != ids {
					t.Errorf("%q got %s", token, got)
				}
			})
		}
	}
	wg.Wait()
}

func TestRateLimit(t *testing.T) {
	_, start := setUp(t)
	url := start(func(c *Config) { c.RateLimit = 3 })
	for range 3 {
		want(t, "under the limit", post(t, url, "", ask).Status, 200)
	}
	r := post(t, url, "learner", ask)
	want(t, "over the limit", r.Type, "p/rate-limited")
	want(t, "says when", r.header.Get("Retry-After") != "", true)
}

func TestMerge(t *testing.T) {
	h := func(chunk, item, a string) Hit {
		return Hit{ChunkID: chunk, RunID: "r", RevNo: 1, ItemID: item, Anchor: json.RawMessage(a)}
	}
	got := merge([]Hit{h("1", "a", `{}`), h("2", "b", `{"slide":1}`)}, []Hit{h("2", "b", `{"slide":1}`), h("3", "b", `{"slide":2}`), h("4", "b", `{"slide":3}`), h("5", "b", `{"slide":4}`)})
	want(t, "both lists win", got[0].itemID, "b")
	want(t, "at most three places", len(got[0].matches), 3)
	want(t, "the whole lesson", string(got[1].matches[0].Anchor), "null")

	s := func(chunk, a, snippet string) Hit {
		return Hit{ChunkID: chunk, RunID: "r", RevNo: 1, ItemID: "a", Anchor: json.RawMessage(a), Snippet: snippet}
	}
	show := func(byVector, byKeyword []Hit) string {
		var out []string
		for _, m := range merge(byVector, byKeyword)[0].matches {
			out = append(out, m.Snippet)
		}
		return strings.Join(out, "|")
	}
	want(t, "the snippet with the words", show([]Hit{s("1", `{"slide":1}`, "meaning"), s("2", `{"slide":1}`, "only meaning")},
		[]Hit{s("1", `{"slide":1}`, "words")}), "words|only meaning")
	want(t, "a sentence of two chunks once", show(
		[]Hit{s("1", `{"slide":1}`, "x"), s("2", `{"slide":1}`, "x"), s("3", `{"slide":2}`, "x"), s("4", `{"slide":1}`, "y"), s("5", `{"slide":1}`, "z")}, nil), "x|x|y")
}

func TestConfig(t *testing.T) {
	_, err := LoadConfig(func(k string) string { return map[string]string{"CORE_URL": "core:8080", "MAX_DISTANCE": "NaN"}[k] })
	for _, s := range []string{"DATABASE_URL", "CORE_URL", "EMBED_URL", "MODEL_ID", "MODEL_VERSION", "MAX_DISTANCE"} {
		if err == nil || !strings.Contains(err.Error(), s) {
			t.Errorf("%s is not named in %v", s, err)
		}
	}
}

// The caller's token goes to Core and nowhere else.
func TestRedirectIsNotFollowed(t *testing.T) {
	f, start := setUp(t)
	var asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		fmt.Fprint(w, `{"items":[]}`)
	}))
	defer other.Close()
	url := start(nil)
	f.redirect = other.URL
	want(t, "status", post(t, url, "learner", ask).Status, 503)
	want(t, "times the other server was asked", asked.Load(), int32(0))
}
