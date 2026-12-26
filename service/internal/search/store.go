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
	perList     int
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
	// 100 is the most that the two functions return.
	s := &Store{pool: pool, model: cfg.ModelID, vers: cfg.ModelVersion, maxDistance: cfg.MaxDistance, perList: 100}
	if _, _, err := s.Search(ctx, nil, "start", nil); err != nil {
		pool.Close()
		return nil, fmt.Errorf("the search database: %w", err)
	}
	return s, nil
}

// Close closes the connections.
func (s *Store) Close() { s.pool.Close() }

// Search runs both searches with the caller's permissions. The permissions are set
// for one transaction, so the next caller on this connection never has them. With no
// vector, it searches by keyword only.
func (s *Store) Search(ctx context.Context, grants []Grant, q string, vector []float32) (byVector, byKeyword []Hit, err error) {
	if grants == nil {
		grants = []Grant{}
	}
	g, err := json.Marshal(grants)
	if err != nil {
		return nil, nil, err
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('search.grants', $1, true)`, string(g)); err != nil {
			return err
		}
		if vector != nil {
			byVector, err = hits(ctx, tx, `SELECT chunk_id::text, run_id::text, rev_no, item_id, anchor, snippet, distance
				FROM search_by_vector($1::text::vector, $2, $3, $4)`, vectorText(vector), s.model, s.vers, s.perList)
			if err != nil {
				return err
			}
			for i, h := range byVector {
				if h.distance > s.maxDistance || h.distance != h.distance {
					byVector = byVector[:i]
					break
				}
			}
		}
		byKeyword, err = hits(ctx, tx, `SELECT chunk_id::text, run_id::text, rev_no, item_id, anchor, snippet, 0::float8
			FROM search_by_keyword($1, $2, $3, $4)`, q, s.model, s.vers, s.perList)
		return err
	})
	return byVector, byKeyword, err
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
