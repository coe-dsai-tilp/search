package search

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hit is one chunk that the database found.
type Hit struct {
	ChunkID  string
	RunID    string
	RevNo    int
	ItemID   string
	Anchor   json.RawMessage
	Snippet  string
	distance float64
}

// Store is the search database. Its login is a member of search_app, which can call
// the two search functions and read no table.
type Store struct {
	pool        *pgxpool.Pool
	model, vers string
	maxDistance float64
}

// How many places each of the two searches returns, at most three of them in one
// lesson. mostHits is the most that the two functions of the database give.
const (
	firstHits = 100
	mostHits  = 300
)

// Found is what one search of the database gave, best first in both lists.
type Found struct {
	ByVector  []Hit
	ByKeyword []Hit
	// More says that a longer search may find other lessons.
	More bool
}

// OpenStore connects, and checks that the login may search.
func OpenStore(ctx context.Context, cfg Config) (*Store, error) {
	pc, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	pc.ConnConfig.RuntimeParams["timezone"] = "Asia/Kolkata"
	pc.ConnConfig.RuntimeParams["application_name"] = "search-service"
	pc.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	s := &Store{pool: pool, model: cfg.ModelID, vers: cfg.ModelVersion, maxDistance: cfg.MaxDistance}
	if _, err := s.Search(ctx, nil, "start", nil, "", 1); err != nil {
		pool.Close()
		return nil, fmt.Errorf("the search database: %w", err)
	}
	return s, nil
}

// Close closes the connections.
func (s *Store) Close() { s.pool.Close() }

// Search runs both searches with the caller's permissions. The permissions are set
// for one transaction, so the next caller on this connection never has them. With no
// vector, it searches by keyword only. run is the uuid of the only Run to search in,
// or "" for all. Each of the two lists has at most limit places.
func (s *Store) Search(ctx context.Context, grants []Grant, q string, vector []float32, run string, limit int) (Found, error) {
	if grants == nil {
		grants = []Grant{}
	}
	g, err := json.Marshal(grants)
	if err != nil {
		return Found{}, err
	}
	var only *string
	if run != "" {
		only = &run
	}
	var f Found
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('search.grants', $1, true)`, string(g)); err != nil {
			return err
		}
		if vector != nil {
			f.ByVector, err = hits(ctx, tx, `SELECT chunk_id::text, run_id::text, rev_no, item_id, anchor, snippet, distance
				FROM search_by_vector($1::text::vector, $2, $3, $4, $5::text::uuid)`, vectorText(vector), s.model, s.vers, limit, only)
			if err != nil {
				return err
			}
			// In one Run the search is exact, so a short list is all there is. Over all
			// Runs it looks at the nearest places only, and may be short for that reason.
			f.More = len(f.ByVector) == limit || run == "" && len(f.ByVector) > 0
			for i, h := range f.ByVector {
				if h.distance > s.maxDistance || h.distance != h.distance {
					f.ByVector, f.More = f.ByVector[:i], false
					break
				}
			}
		}
		f.ByKeyword, err = hits(ctx, tx, `SELECT chunk_id::text, run_id::text, rev_no, item_id, anchor, snippet, 0::float8
			FROM search_by_keyword($1, $2, $3, $4, $5::text::uuid)`, q, s.model, s.vers, limit, only)
		f.More = f.More || len(f.ByKeyword) == limit
		return err
	})
	if err != nil {
		return Found{}, err
	}
	return f, nil
}

func hits(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]Hit, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Hit, error) {
		var h Hit
		err := row.Scan(&h.ChunkID, &h.RunID, &h.RevNo, &h.ItemID, &h.Anchor, &h.Snippet, &h.distance)
		return h, err
	})
}

func vectorText(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}
