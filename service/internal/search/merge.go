package search

import (
	"cmp"
	"encoding/json"
	"slices"
)

// Match is one place in a lesson.
type Match struct {
	Anchor  json.RawMessage `json:"anchor"`
	Snippet string          `json:"snippet"`
}

// lesson is one lesson of one revision, with the places found in it.
type lesson struct {
	runID   string
	revNo   int
	itemID  string
	score   float64
	matches []Match
}

const (
	fusionK    = 60 // the usual constant of reciprocal rank fusion
	maxMatches = 3
)

// merge joins the two lists by reciprocal rank fusion: a place that both lists have
// high up comes first. A lesson counts as much as its best place, so a long lesson
// does not win by having many weak ones.
func merge(lists ...[]Hit) []lesson {
	type scored struct {
		Hit
		score float64
	}
	chunks := map[string]*scored{}
	var order []*scored
	for _, list := range lists {
		for i, h := range list {
			c := chunks[h.ChunkID]
			if c == nil {
				c = &scored{Hit: h}
				chunks[h.ChunkID] = c
				order = append(order, c)
			}
			c.score += 1 / float64(fusionK+i+1)
		}
	}
	// By id when equal, so that the same search always gives the same order.
	slices.SortFunc(order, func(a, b *scored) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.ChunkID, b.ChunkID))
	})

	type key struct {
		run  string
		rev  int
		item string
	}
	at := map[key]int{}
	var out []lesson
	for _, c := range order {
		k := key{c.RunID, c.RevNo, c.ItemID}
		i, seen := at[k]
		if !seen {
			i = len(out)
			at[k] = i
			out = append(out, lesson{runID: c.RunID, revNo: c.RevNo, itemID: c.ItemID, score: c.score})
		}
		if len(out[i].matches) < maxMatches {
			out[i].matches = append(out[i].matches, Match{anchor(c.Anchor), c.Snippet})
		}
	}
	return out
}

// anchor is null for a chunk that stands for the whole lesson.
func anchor(a json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(a, &m) != nil || len(m) == 0 {
		return json.RawMessage("null")
	}
	return a
}
