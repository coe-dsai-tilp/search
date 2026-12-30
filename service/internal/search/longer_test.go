package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const (
	crowded = "00000000-0000-4000-8000-0000000000d1"
	small   = "00000000-0000-4000-8000-0000000000d2"
)

// addRun puts an open Run in the search database, with lessons of so many chunks each.
// All chunks have the same text. Their names are the first letter and a number.
func addRun(t *testing.T, run, letter string, lessons, chunks int, text string) (names []string) {
	t.Helper()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, os.Getenv("TEST_ADMIN_URL"))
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
	do(`SELECT search_run_put($1,$2,$3,'running','open','all',now()-interval '1 day',1,now())`, run, courseA, orgA)
	do(`INSERT INTO search_index (run_id,rev_no,embedding_model_id,embedding_model_version,status,finished_at) VALUES ($1,1,'m','1','succeeded',now())`, run)
	do(`INSERT INTO search_item (run_id,rev_no,item_id,kind) SELECT $1,1,$2::text||n,'video' FROM generate_series(1,$3::int) n`, run, letter, lessons)
	do(`INSERT INTO search_unit (search_item_id,unit_no,modality,anchor,s3_key,generated_by) SELECT id,1,'video','{"slide":1}','k','{}' FROM search_item WHERE run_id=$1`, run)
	do(`INSERT INTO search_chunk (search_index_id,run_id,rev_no,search_item_id,search_unit_id,chunk_no,chunk_kind,anchor,chunk_text,embedding)
		SELECT x.id,x.run_id,1,i.id,u.id,n,'chunk',jsonb_build_object('slide',n),$2,$3::text::vector
		  FROM search_item i JOIN search_index x USING (run_id) JOIN search_unit u ON u.search_item_id=i.id, generate_series(1,$4::int) n WHERE i.run_id=$1`,
		run, text, vectorText(StandInVector(text)), chunks)
	for n := range lessons {
		names = append(names, fmt.Sprintf("%s%d", letter, n+1))
	}
	return names
}

// better comes before every other lesson about aliasing, in both searches.
const better = "aliasing aliasing aliasing aliasing"

// A Run full of better matches hides nothing of another Run, however many they are.
func TestOneRunInACrowd(t *testing.T) {
	f, start := setUp(t)
	f.runs[crowded] = 1
	f.extra[crowded] = addRun(t, crowded, "c", 400, 1, better)
	url := start(nil)
	want(t, "one run", post(t, url, "", `{"filter":{"q":"aliasing","run":"`+openRun+`"}}`).ids(), "o-1")
	want(t, "by its short form", post(t, url, "staff", `{"filter":{"q":"aliasing","run":"aaa-001"}}`).ids(), "o-1 o-3")
	all := post(t, url, "", `{"filter":{"q":"aliasing"},"limit":20}`)
	want(t, "all runs", len(all.Items), 20)
	want(t, "best first", all.Items[0].Run.ID, crowded)
}

// A long lesson takes a few places, not all of them.
func TestLongLesson(t *testing.T) {
	f, start := setUp(t)
	f.runs[crowded], f.runs[small] = 1, 1
	f.extra[crowded] = addRun(t, crowded, "c", 1, 350, better)
	f.extra[small] = addRun(t, small, "s", 12, 1, "aliasing in short")
	r := post(t, start(nil), "", ask)
	want(t, "a full page", len(r.Items), 10)
	want(t, "best first", r.Items[0].ItemID, "c1")
	want(t, "its places", len(r.Items[0].Matches), 3)
}

// Core drops all that the first search found, because the Run has a new revision.
func TestStaleLessonsAreSearchedPast(t *testing.T) {
	f, start := setUp(t)
	f.runs[crowded] = 2
	f.extra[crowded] = addRun(t, crowded, "c", 150, 1, better)
	url := start(nil)
	for token, ids := range map[string]string{"": "g-2 o-1", "learner": "g-1 g-2 o-1"} {
		f.seen = nil
		want(t, "found further down", post(t, url, token, ask).ids(), ids)
		once(t, f)
	}
	url = start(func(c *Config) { c.EmbedURL = "http://127.0.0.1:1" })
	want(t, "keyword only", post(t, url, "", ask).ids(), "g-2 o-1")
}

func once(t *testing.T, f *fakeCore) {
	t.Helper()
	slices.Sort(f.seen)
	if n := len(f.seen); n != len(slices.Compact(f.seen)) {
		t.Errorf("Core was asked the same twice, in %d questions", n)
	}
}

// The snippet is the sentence that matches, not the start of the chunk.
func TestSnippetIsTheMatch(t *testing.T) {
	f, start := setUp(t)
	f.runs[crowded], f.runs[small] = 1, 1
	said := []string{"Welcome back to the course.", "Today is about sound.", "Undersampling causes false tones.", "Goodbye."}
	text := strings.Join(said, " ")
	f.extra[crowded] = addRun(t, crowded, "c", 1, 1, text)
	f.extra[small] = addRun(t, small, "s", 1, 1, "Undersampling again, in an old index.")
	db, err := pgx.Connect(t.Context(), os.Getenv("TEST_ADMIN_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for i, s := range said {
		if _, err := db.Exec(t.Context(), `INSERT INTO search_passage (search_chunk_id,passage_no,passage_text,embedding)
			SELECT id,$2,$3,$4::text::vector FROM search_chunk WHERE run_id=$1`, crowded, i, s, vectorText(StandInVector(s))); err != nil {
			t.Fatal(err)
		}
	}
	snippets := func(url, q string) string {
		var out []string
		for _, i := range post(t, url, "", `{"filter":{"q":"`+q+`"}}`).Items {
			out = append(out, i.Matches[0].Snippet)
		}
		slices.Sort(out)
		return strings.Join(out, "|")
	}
	url := start(nil)
	want(t, "both searches", snippets(url, "undersampling"), "Undersampling again, in an old index.|"+said[2])
	// All the words are not in one chunk, so only the search by meaning finds this.
	want(t, "by meaning", snippets(url, "sound xylophone"), said[1])
	url = start(func(c *Config) { c.EmbedURL = "http://127.0.0.1:1" })
	want(t, "by keyword", snippets(url, "undersampling"), "Undersampling again, in an old index.|"+said[2])
}

func TestMayThereBeMore(t *testing.T) {
	setUp(t)
	addRun(t, crowded, "c", 5, 1, better)
	open := func(maxDistance float64) *Store {
		s, err := OpenStore(t.Context(), Config{DatabaseURL: os.Getenv("TEST_DATABASE_URL"), ModelID: "m", ModelVersion: "1", MaxDistance: maxDistance})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	far, near := open(2), open(0.01)
	// Nothing is indexed with this model.
	none := open(2)
	none.model = "other"
	v := StandInVector("aliasing")
	for name, c := range map[string]struct {
		s      *Store
		q      string
		vector []float32
		run    string
		limit  int
		want   bool
	}{
		"all runs, not cut":            {far, "aliasing", v, "", 100, true},
		"all runs, cut":                {near, "aliasing", v, "", 100, false},
		"cut, but the words are full":  {near, "aliasing", v, "", 7, true},
		"one run, all of it seen":      {far, "aliasing", v, crowded, 6, false},
		"one run, full":                {far, "nothing", v, crowded, 5, true},
		"no vector, all seen":          {far, "aliasing", nil, "", 100, false},
		"no vector, full":              {far, "aliasing", nil, "", 2, true},
		"no vector, one run, all seen": {far, "aliasing", nil, crowded, 6, false},
		"nothing there":                {far, "aliasing", v, small, 100, false},
		"all runs, nothing found":      {none, "aliasing", v, "", 100, true},
	} {
		f, err := c.s.Search(t.Context(), nil, c.q, c.vector, c.run, c.limit)
		if err != nil {
			t.Fatal(err)
		}
		want(t, name, f.More, c.want)
	}
}

// fakeStore answers from a list: the first search, then the longer one.
type fakeStore struct {
	answers []Found
	errs    []error
	asked   []string
}

func (s *fakeStore) Search(ctx context.Context, _ []Grant, _ string, _ []float32, run string, limit int) (Found, error) {
	n := len(s.asked)
	s.asked = append(s.asked, fmt.Sprintf("%s%d", run, limit))
	if n >= len(s.answers) {
		return Found{}, errors.New("asked too often")
	}
	if _, ok := ctx.Deadline(); ok != (n == 1) {
		return Found{}, errors.New("only the longer search has a time limit of its own")
	}
	return s.answers[n], s.errs[n]
}

func TestTheLongerSearch(t *testing.T) {
	hit := func(run, item string, rev int) Hit {
		return Hit{ChunkID: item, RunID: run, RevNo: rev, ItemID: item, Anchor: json.RawMessage(`{"slide":1}`), Snippet: item}
	}
	stale, one, two, teaser := hit(openRun, "o-old", 9), hit(openRun, "o-1", 1), hit(openRun, "o-2", 1), hit(gated, "g-2", 1)
	first := Found{ByVector: []Hit{stale, two}, More: true}
	broken := errors.New("statement timeout")
	for name, c := range map[string]struct {
		answers []Found
		errs    []error
		body    string
		breakIt string // Core fails for this path
		status  int
		items   string // in order
		asked   string
	}{
		"enough at once":       {[]Found{{ByVector: []Hit{two, one}, More: true}}, []error{nil}, `,"limit":2`, "", 200, "o-2 o-1", "100"},
		"no more to find":      {[]Found{{ByVector: []Hit{stale, two}}}, []error{nil}, "", "", 200, "o-2", "100"},
		"more":                 {[]Found{first, {ByVector: []Hit{stale, two, one, teaser}, More: true}}, []error{nil, nil}, "", "", 200, "o-2 o-1 g-2", "100 300"},
		"more than asked for":  {[]Found{first, {ByVector: []Hit{stale, two, one, teaser}}}, []error{nil, nil}, `,"limit":2`, "", 200, "o-2 o-1", "100 300"},
		"nothing new":          {[]Found{{ByVector: []Hit{two, one}, More: true}, {ByVector: []Hit{one, two}}}, []error{nil, nil}, "", "", 200, "o-2 o-1", "100 300"},
		"one run":              {[]Found{first, {ByVector: []Hit{two, one}}}, []error{nil, nil}, `,"run":"aaa-001"`, "", 200, "o-2 o-1", openRun + "100 " + openRun + "300"},
		"the first fails":      {[]Found{{}}, []error{broken}, "", "", 500, "", "100"},
		"the longer one fails": {[]Found{first, {}}, []error{nil, broken}, "", "", 200, "o-2", "100 300"},
		"Core fails then":      {[]Found{first, {ByVector: []Hit{two, teaser}}}, []error{nil, nil}, "", "/runs/" + gated, 503, "", "100 300"},
	} {
		t.Run(name, func(t *testing.T) {
			f, cfg := newFakeCore(t)
			if c.breakIt != "" {
				f.status[c.breakIt] = 500
			}
			s := &fakeStore{answers: c.answers, errs: c.errs}
			body := `{"filter":{"q":"x"}` + c.body + `}`
			if strings.Contains(c.body, "run") {
				body = `{"filter":{"q":"x"` + c.body + `}}`
			}
			r := post(t, serve(t, cfg, s), "", body)
			want(t, "status", r.Status, c.status)
			var items []string
			for _, i := range r.Items {
				items = append(items, i.ItemID)
			}
			want(t, "lessons", strings.Join(items, " "), c.items)
			want(t, "searches", strings.Join(s.asked, " "), c.asked)
			if name != "one run" { // there, Core gives the uuid first
				once(t, f)
			}
		})
	}
}
