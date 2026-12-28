package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coe-dsai-tilp/search/embed"
)

// fake makes a vector from the length of the text, and can fail.
type fake struct{ err error }

func (f fake) Texts(_ context.Context, texts []string) ([][]float32, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = make([]float32, embed.Dim)
		out[i][len(t)%embed.Dim] = 1
	}
	return out, nil
}

// counting is fake, and keeps how many texts it got.
type counting struct {
	fake
	texts, most int
}

func (c *counting) Texts(ctx context.Context, texts []string) ([][]float32, error) {
	c.texts += len(texts)
	c.most = max(c.most, len(texts))
	return c.fake.Texts(ctx, texts)
}

const (
	runID    = "d0000000-0000-4000-8000-000000000003"
	otherID  = "d0000000-0000-4000-8000-000000000004"
	courseID = "c0000000-0000-4000-8000-000000000002"
	orgID    = "0e000000-0000-4000-8000-000000000001"
)

// open connects as a member of search_worker, and as one of search_app. Without
// tests/run.sh there is no database, and the test is left out.
func open(t *testing.T) (worker, app *pgx.Conn) {
	t.Helper()
	var conns []*pgx.Conn
	for _, name := range []string{"TEST_WORKER_URL", "TEST_APP_URL"} {
		if os.Getenv(name) == "" {
			t.Skip("needs a database: sh tests/run.sh")
		}
		c, err := pgx.Connect(t.Context(), os.Getenv(name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		conns = append(conns, c)
	}
	if _, err := conns[0].Exec(t.Context(), `DELETE FROM search_index`); err != nil {
		t.Fatal(err)
	}
	if _, err := conns[0].Exec(t.Context(), `DELETE FROM search_item`); err != nil {
		t.Fatal(err)
	}
	return conns[0], conns[1]
}

func set(status string, rev int, at time.Time) SettingsFile {
	all := "all"
	one := Settings{RunID: runID, CourseID: courseID, OrgID: orgID, Status: status,
		AccessMode: "open", AccessAudience: &all, CurrentRev: &rev}
	two := one
	two.RunID = otherID
	return SettingsFile{CheckedAt: at, Runs: []Settings{one, two}}
}

func sample(rev int) Lessons {
	l := Lessons{RunID: runID, RevNo: rev, Course: "Python Basics", Language: "english", Items: []Item{
		{ItemID: "one", Title: "Loops", Kind: "video", Units: []Unit{
			{Modality: "video", Anchor: []byte(`{"t_start": 1, "t_end": 2}`), Text: "Repeat a block of code."},
			{Modality: "video", Anchor: []byte(`{"t_start": 3, "t_end": 4}`), Text: strings.Repeat("word ", 400)},
		}},
		{ItemID: "two", Title: "Answers", Kind: "pdf", Units: []Unit{
			{Modality: "pdf", Anchor: []byte(`{"page_start": 1, "page_end": 1}`), Text: "Repeat the secret."},
		}},
	}}
	l.Items[1].Flags.Hidden = true
	return l
}

// find searches as the service would for someone signed out.
func find(t *testing.T, app *pgx.Conn, q string) string {
	t.Helper()
	rows, err := app.Query(t.Context(), `SELECT item_id || anchor::text FROM search_by_keyword($1, $2, $3, 20) ORDER BY 1`, q, embed.ID, embed.Version)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(got, " ")
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func TestIndex(t *testing.T) {
	db, app := open(t)
	ctx := t.Context()
	at := time.Now().Add(-24 * time.Hour)

	if _, _, err := indexLessons(ctx, db, fake{}, Lessons{RunID: orgID, RevNo: 1, Language: "english", Items: sample(1).Items}, false); err == nil {
		t.Error("a run without settings was indexed")
	}
	if n, err := putSettings(ctx, db, set("running", 1, at)); err != nil || n != 2 {
		t.Fatalf("settings: %d, %v", n, err)
	}

	// The model fails: nothing is found, the reason is kept, and the next try works.
	if _, _, err := indexLessons(ctx, db, fake{err: errors.New("model is down")}, sample(1), false); err == nil {
		t.Error("no error when the model is down")
	}
	want(t, "after a failure", find(t, app, "repeat"), "")
	var problem string
	if err := db.QueryRow(ctx, `SELECT problem->>'detail' FROM search_index WHERE status = 'failed'`).Scan(&problem); err != nil {
		t.Fatal(err)
	}
	want(t, "problem", problem, "model is down")

	n, done, err := indexLessons(ctx, db, fake{}, sample(1), false)
	if err != nil || !done || n != 7 {
		t.Fatalf("index: %d chunks, done %v, %v", n, done, err)
	}
	want(t, "text, without the hidden lesson", find(t, app, "repeat"), `one{"t_end": 2, "t_start": 1}`)
	want(t, "title", find(t, app, "loops"), `one{}`)
	want(t, "hidden title", find(t, app, "answers"), "")

	if _, done, err := indexLessons(ctx, db, fake{}, sample(1), false); err != nil || done {
		t.Errorf("the second time: done %v, %v", done, err)
	}
	if n, done, err := indexLessons(ctx, db, fake{}, sample(1), true); err != nil || !done || n != 7 {
		t.Errorf("replace: %d, %v, %v", n, done, err)
	}
	var rows string
	if err := db.QueryRow(ctx, `SELECT concat_ws(' ', (SELECT count(*) FROM search_index), (SELECT count(*) FROM search_item),
		(SELECT count(*) FROM search_unit), (SELECT count(*) FROM search_chunk))`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	want(t, "rows", rows, "1 2 3 7")

	// Settings: an older answer changes nothing, a newer one works at once.
	if n, err := putSettings(ctx, db, set("suspended", 1, at.Add(-time.Hour))); err != nil || n != 0 {
		t.Errorf("older settings: %d, %v", n, err)
	}
	want(t, "after older settings", find(t, app, "loops"), `one{}`)
	if _, err := putSettings(ctx, db, set("suspended", 1, at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	want(t, "suspended", find(t, app, "loops"), "")

	// A new revision is found once Core says that it is the current one.
	if _, _, err := indexLessons(ctx, db, fake{}, sample(2), false); err != nil {
		t.Fatal(err)
	}
	if _, err := putSettings(ctx, db, set("running", 2, at.Add(2*time.Hour))); err != nil {
		t.Fatal(err)
	}
	want(t, "new revision", find(t, app, "loops"), `one{}`)
}

// What Core says about a lesson decides who finds it, so all of it must be stored.
func TestFlagsAndStart(t *testing.T) {
	db, app := open(t)
	ctx := t.Context()
	f := set("running", 1, time.Now())
	f.Runs[0].AccessMode, f.Runs[0].AccessAudience = "closed", nil
	if _, err := putSettings(ctx, db, f); err != nil {
		t.Fatal(err)
	}
	l := sample(1)
	later := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	l.Items[1].Flags.Hidden = false
	l.Items[1].StartsAt = &later
	l.Items = append(l.Items, Item{ItemID: "three", Title: "Welcome", Kind: "video"}, Item{ItemID: "four", Title: "Extra", Kind: "pdf"})
	l.Items[2].Flags.Teaser = true
	l.Items[3].Flags.Preview = true
	if _, _, err := indexLessons(ctx, db, fake{}, l, false); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(ctx, `SELECT string_agg(concat_ws(' ', item_id, title, kind, teaser, preview, hidden, starts_at = $1), ', ' ORDER BY item_id)
		FROM search_item`, later).Scan(&got); err != nil {
		t.Fatal(err)
	}
	want(t, "stored", got, "four Extra pdf f t f, one Loops video f f f, three Welcome video t f f, two Answers pdf f f f t")

	// An enrolled learner finds what has started. Someone signed out finds the teaser.
	want(t, "signed out", find(t, app, "welcome or loops or answers"), "three{}")
	if _, err := app.Exec(ctx, `SELECT set_config('search.grants', $1, false)`,
		`[{"permission": "content.read_enrolled", "scope_type": "run", "scope_id": "`+runID+`"}]`); err != nil {
		t.Fatal(err)
	}
	want(t, "learner", find(t, app, "welcome or loops or answers"), "one{} three{}")
}

// Another model shares the lessons of a revision. They must be the same.
func TestTwoModels(t *testing.T) {
	db, _ := open(t)
	ctx := t.Context()
	if _, err := putSettings(ctx, db, set("running", 1, time.Now())); err != nil {
		t.Fatal(err)
	}
	if _, _, err := indexLessons(ctx, db, fake{}, sample(1), false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE search_index SET embedding_model_id = 'another'`); err != nil {
		t.Fatal(err)
	}
	changed := sample(1)
	changed.Items[1].Flags.Hidden = false
	if _, _, err := indexLessons(ctx, db, fake{}, changed, false); err == nil {
		t.Error("a changed lesson was stored under the same revision")
	}
	if _, done, err := indexLessons(ctx, db, fake{}, sample(1), false); err != nil || !done {
		t.Errorf("the same lessons: done %v, %v", done, err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM search_item`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d lessons, %v", n, err)
	}
}

// Each sentence is stored with its own vector, and is what search shows.
func TestStoredPassages(t *testing.T) {
	db, app := open(t)
	ctx := t.Context()
	if _, err := putSettings(ctx, db, set("running", 1, time.Now())); err != nil {
		t.Fatal(err)
	}
	l := sample(1)
	const last = "Aliasing, i.e. false tones, is the result."
	l.Items[0].Units = []Unit{{Modality: "video", Anchor: []byte(`{"t_start": 1, "t_end": 2}`),
		Text: "We  measure a\nsound. Dr. Rao measures too slowly. " + last + "\n\n" + strings.Repeat("long ", 50) + "end."}}
	calls := &counting{}
	n, done, err := indexLessons(ctx, db, calls, l, false)
	if err != nil || !done || n != 4 {
		t.Fatalf("%d chunks, done %v, %v", n, done, err)
	}
	// Two titles, two chunks and six passages, of which one is its whole chunk.
	if calls.texts != 9 || calls.most > batch {
		t.Errorf("%d texts, at most %d at once", calls.texts, calls.most)
	}

	stored := func() string {
		var got string
		if err := db.QueryRow(ctx, `SELECT coalesce(string_agg(left(p.passage_text, 34), '|' ORDER BY c.chunk_text <> p.passage_text DESC, p.passage_no), '')
			|| ' ' || count(*) FILTER (WHERE c.chunk_kind = 'summary') || ' ' || count(*) FILTER (WHERE vector_norm(p.embedding) <> 1)
			FROM search_passage p JOIN search_chunk c ON c.id = p.search_chunk_id`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	long := strings.TrimSpace(strings.Repeat("long ", 7))[:34]
	passages := "We measure a sound.|Dr. Rao measures too slowly.|" + last[:34] + "|" + long + "|" + long + "|Repeat the secret. 0 0"
	want(t, "passages", stored(), passages)

	var snippet string
	if err := app.QueryRow(ctx, `SELECT snippet FROM search_by_keyword('aliasing', $1, $2)`, embed.ID, embed.Version).Scan(&snippet); err != nil {
		t.Fatal(err)
	}
	want(t, "by keyword", snippet, last)
	// The vector of the stand-in is the length, so this is nearest to that sentence.
	v, _ := fake{}.Texts(ctx, []string{last})
	if err := app.QueryRow(ctx, `SELECT snippet FROM search_by_vector($1::text::vector, $2, $3) WHERE anchor <> '{}'`,
		embed.Literal(v[0]), embed.ID, embed.Version).Scan(&snippet); err != nil {
		t.Fatal(err)
	}
	want(t, "by meaning", snippet, last)

	if _, _, err := indexLessons(ctx, db, fake{}, l, true); err != nil {
		t.Fatal(err)
	}
	want(t, "indexed again", stored(), passages)
	if _, _, err := indexLessons(ctx, db, fake{err: errors.New("model is down")}, l, true); err == nil {
		t.Error("no error when the model is down")
	}
	want(t, "after a failure", stored(), " 0 0")
}

func TestSamplesAndMistakes(t *testing.T) {
	files, _ := filepath.Glob("../samples/*.json")
	if len(files) != 3 {
		t.Fatalf("%d sample files", len(files))
	}
	for _, f := range files {
		var l Lessons
		if err := readFile(f, &l); err != nil {
			t.Error(err)
		} else if err := l.check(); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	bad := map[string]func(*Lessons){
		"no items":      func(l *Lessons) { l.Items = nil },
		"no revision":   func(l *Lessons) { l.RevNo = 0 },
		"same id twice": func(l *Lessons) { l.Items[1].ItemID = "one" },
		"no text":       func(l *Lessons) { l.Items[0].Units[0].Text = " " },
		"no anchor":     func(l *Lessons) { l.Items[0].Units[0].Anchor = []byte("{}") },
	}
	for name, change := range bad {
		l := sample(1)
		change(&l)
		if l.check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	misspelt := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(misspelt, []byte(`{"items": [{"flags": {"hiden": true}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if readFile(misspelt, new(Lessons)) == nil {
		t.Error("a misspelt field was accepted")
	}
}
