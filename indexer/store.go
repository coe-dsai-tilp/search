package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/coe-dsai-tilp/search/embed"
)

// embedder is embed.Client, or a stand-in for the checks.
type embedder interface {
	Texts(ctx context.Context, texts []string) ([][]float32, error)
}

const batch = 16 // texts in one call to the model

// putSettings stores what Core said about each Run, and returns how many answers
// were stored. An answer older than the stored one is left out.
func putSettings(ctx context.Context, db *pgx.Conn, f SettingsFile) (int, error) {
	stored := 0
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, s := range f.Runs {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT search_run_put($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				s.RunID, s.CourseID, s.OrgID, s.Status, s.AccessMode, s.AccessAudience,
				s.StartsAt, s.CurrentRev, f.CheckedAt).Scan(&ok)
			if err != nil {
				return fmt.Errorf("run %s: %w", s.RunID, err)
			}
			if ok {
				stored++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return stored, nil
}

// indexLessons stores one revision of a Run, and returns how many chunks it made.
// A revision that is indexed already is left alone, and done is false. With
// replace, it is deleted and made again.
//
// Until the last step the index is not succeeded, so nobody finds half of it.
func indexLessons(ctx context.Context, db *pgx.Conn, e embedder, l Lessons, replace bool) (n int, done bool, err error) {
	// One indexer at a time for a Run. The lock ends with the connection too.
	if _, err := db.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('search.index.' || lower($1), 0))`, l.RunID); err != nil {
		return 0, false, err
	}
	defer func() {
		_, _ = db.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended('search.index.' || lower($1), 0))`, l.RunID)
	}()

	var known bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM search_run WHERE run_id = $1)`, l.RunID).Scan(&known); err != nil {
		return 0, false, err
	}
	if !known {
		return 0, false, fmt.Errorf("run %s has no settings yet. Store them first", l.RunID)
	}

	index, skip, err := start(ctx, db, l, replace)
	if err != nil || skip {
		return 0, false, err
	}
	n, err = fill(ctx, db, e, l, index)
	if err != nil {
		problem, _ := json.Marshal(map[string]string{"detail": err.Error()})
		// The program may be stopping, so this does not use ctx.
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, markErr := db.Exec(late, `UPDATE search_index SET status = 'failed', finished_at = now(), problem = $2 WHERE id = $1`, index, problem)
		return 0, false, errors.Join(err, markErr)
	}
	return n, true, nil
}

// start makes the row of the index, or finds that there is nothing to do. What an
// earlier try left behind is deleted.
func start(ctx context.Context, db *pgx.Conn, l Lessons, replace bool) (index string, skip bool, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM search_index WHERE run_id = $1 AND rev_no = $2
			AND embedding_model_id = $3 AND embedding_model_version = $4`,
			l.RunID, l.RevNo, embed.ID, embed.Version).Scan(&status)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if status == "succeeded" && !replace {
			skip = true
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM search_index WHERE run_id = $1 AND rev_no = $2
			AND embedding_model_id = $3 AND embedding_model_version = $4`,
			l.RunID, l.RevNo, embed.ID, embed.Version); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO search_index
			(run_id, rev_no, embedding_model_id, embedding_model_version, ts_config, status, started_at)
			VALUES ($1, $2, $3, $4, $5::text::regconfig, 'processing', now()) RETURNING id::text`,
			l.RunID, l.RevNo, embed.ID, embed.Version, l.Language).Scan(&index)
	})
	return index, skip, err
}

// fill makes the vectors, then stores the lessons and marks the index as
// succeeded in one transaction. It returns how many chunks there are.
func fill(ctx context.Context, db *pgx.Conn, e embedder, l Lessons, index string) (int, error) {
	perItem := make([][]chunk, len(l.Items))
	var texts []string
	at := map[string]int{} // where each text is. Many are there twice, and are embedded once.
	add := func(text string) {
		if _, ok := at[text]; !ok {
			at[text] = len(texts)
			texts = append(texts, text)
		}
	}
	n := 0
	for i, it := range l.Items {
		perItem[i] = chunks(l.Course, it)
		n += len(perItem[i])
		for _, c := range perItem[i] {
			add(c.input())
			for _, p := range c.passages {
				add(p)
			}
		}
	}
	vectors := make([][]float32, 0, len(texts))
	for i := 0; i < len(texts); i += batch {
		v, err := e.Texts(ctx, texts[i:min(i+batch, len(texts))])
		if err != nil {
			return 0, err
		}
		vectors = append(vectors, v...)
	}

	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		// The lessons of a revision are shared by the indexes of all models. If
		// another model uses them, they stay, and must be the same.
		if _, err := tx.Exec(ctx, `DELETE FROM search_item i WHERE i.run_id = $1 AND i.rev_no = $2
			AND NOT EXISTS (SELECT 1 FROM search_chunk c WHERE c.search_item_id = i.id)`, l.RunID, l.RevNo); err != nil {
			return err
		}
		for i, it := range l.Items {
			item, units, err := putItem(ctx, tx, l, it)
			if err != nil {
				return fmt.Errorf("item %s: %w", it.ItemID, err)
			}
			for _, c := range perItem[i] {
				var unit *string
				if c.unit >= 0 {
					unit = &units[c.unit]
				}
				var id string
				if err := tx.QueryRow(ctx, `INSERT INTO search_chunk
					(search_index_id, run_id, rev_no, search_item_id, search_unit_id, chunk_no,
					 chunk_kind, anchor, context, chunk_text, ts_config, embedding)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8::text::jsonb, $9, $10, $11::text::regconfig, $12::text::vector) RETURNING id::text`,
					index, l.RunID, l.RevNo, item, unit, c.no, c.kind, c.anchor, c.context, c.text,
					l.Language, embed.Literal(vectors[at[c.input()]])).Scan(&id); err != nil {
					return fmt.Errorf("item %s: %w", it.ItemID, err)
				}
				if err := putPassages(ctx, tx, id, c.passages, func(p string) []float32 { return vectors[at[p]] }); err != nil {
					return fmt.Errorf("item %s: %w", it.ItemID, err)
				}
			}
		}
		_, err := tx.Exec(ctx, `UPDATE search_index SET status = 'succeeded', finished_at = now() WHERE id = $1`, index)
		return err
	})
	return n, err
}

// putPassages stores the passages of a chunk, each with its own vector.
func putPassages(ctx context.Context, tx pgx.Tx, chunk string, passages []string, vector func(string) []float32) error {
	if len(passages) == 0 {
		return nil
	}
	vectors := make([]string, len(passages))
	for i, p := range passages {
		vectors[i] = embed.Literal(vector(p))
	}
	_, err := tx.Exec(ctx, `INSERT INTO search_passage (search_chunk_id, passage_no, passage_text, embedding)
		SELECT $1::text::uuid, p.no - 1, p.passage, p.vector::vector
		  FROM unnest($2::text[], $3::text[]) WITH ORDINALITY AS p (passage, vector, no)`, chunk, passages, vectors)
	return err
}

// putItem stores a lesson and its units, or finds the ones stored for another
// model. It returns their ids.
func putItem(ctx context.Context, tx pgx.Tx, l Lessons, it Item) (item string, units []string, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO search_item
		(run_id, rev_no, item_id, title, kind, teaser, preview, hidden, starts_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (run_id, rev_no, item_id) DO NOTHING RETURNING id::text`,
		l.RunID, l.RevNo, it.ItemID, it.Title, it.Kind,
		it.Flags.Teaser, it.Flags.Preview, it.Flags.Hidden, it.StartsAt).Scan(&item)
	if errors.Is(err, pgx.ErrNoRows) {
		return sameItem(ctx, tx, l, it)
	}
	if err != nil {
		return "", nil, err
	}
	for n, u := range it.Units {
		var id string
		// There is no file store yet, so s3_key only says where the text came from.
		source := cmp.Or(u.source, "sample")
		err := tx.QueryRow(ctx, `INSERT INTO search_unit (search_item_id, unit_no, modality, anchor, s3_key, generated_by)
			VALUES ($1, $2, $3, $4::text::jsonb, $5, jsonb_build_object('source', $6::text)) RETURNING id::text`,
			item, n, u.Modality, string(u.Anchor), fmt.Sprintf("%s/%s/%d/%s/%d", source, l.RunID, l.RevNo, it.ItemID, n), source).Scan(&id)
		if err != nil {
			return "", nil, err
		}
		units = append(units, id)
	}
	return item, units, nil
}

// sameItem finds a lesson that another model has indexed. A revision never
// changes, so a difference is an error.
func sameItem(ctx context.Context, tx pgx.Tx, l Lessons, it Item) (item string, units []string, err error) {
	var same bool
	err = tx.QueryRow(ctx, `SELECT id::text, (title, kind, teaser, preview, hidden) = ($4, $5, $6, $7, $8)
			AND starts_at IS NOT DISTINCT FROM $9::timestamptz
		  FROM search_item WHERE run_id = $1 AND rev_no = $2 AND item_id = $3`,
		l.RunID, l.RevNo, it.ItemID, it.Title, it.Kind,
		it.Flags.Teaser, it.Flags.Preview, it.Flags.Hidden, it.StartsAt).Scan(&item, &same)
	if err != nil {
		return "", nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM search_unit WHERE search_item_id = $1 ORDER BY unit_no`, item)
	if err != nil {
		return "", nil, err
	}
	units, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", nil, err
	}
	if !same || len(units) != len(it.Units) {
		return "", nil, errors.New("another model has indexed this revision with different lessons. A revision never changes")
	}
	return item, units, nil
}
