package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Settings is what Core says about one Run.
type Settings struct {
	RunID          string     `json:"run_id"`
	CourseID       string     `json:"course_id"`
	OrgID          string     `json:"org_id"`
	Status         string     `json:"status"`
	AccessMode     string     `json:"access_mode"`
	AccessAudience *string    `json:"access_audience"`
	StartsAt       *time.Time `json:"starts_at"`
	CurrentRev     *int       `json:"current_rev"`
	// Items are the lessons of the current revision, if they were asked for.
	Items []Gate `json:"items"`
}

// SettingsFile is Core's answer about several Runs. CheckedAt is when Core was
// asked: the database ignores an answer older than the one it has.
type SettingsFile struct {
	CheckedAt time.Time  `json:"checked_at"`
	Runs      []Settings `json:"runs"`
}

// Lessons is one revision of a Run, with the text of its lessons.
type Lessons struct {
	RunID  string `json:"run_id"`
	RevNo  int    `json:"rev_no"`
	Course string `json:"course"`
	// Language is a PostgreSQL text search configuration, such as english.
	Language string `json:"language"`
	Items    []Item `json:"items"`
}

// Item is one lesson. Flags and StartsAt are those of Core: useCore replaces what
// the file says. Without StartsAt, the lesson starts with the Run.
type Item struct {
	ItemID string `json:"item_id"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	Flags  struct {
		Teaser  bool `json:"teaser"`
		Preview bool `json:"preview"`
		Hidden  bool `json:"hidden"`
	} `json:"flags"`
	StartsAt *time.Time `json:"starts_at"`
	Units    []Unit     `json:"units"`
	// File is a PDF, or the captions of a video, to read the units from. Its path is
	// below the folder of the lessons file. Give this or Units.
	File string `json:"file"`
}

// Unit is the text of one place in a lesson: a page, a slide, a stretch of video.
type Unit struct {
	Modality string          `json:"modality"`
	Anchor   json.RawMessage `json:"anchor"`
	Text     string          `json:"text"`
	source   string          // what read it from a file, or empty for a sample
}

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	modalities  = []string{"text", "pdf", "slides", "sheet", "image", "video"}
)

func readFile(path string, into any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	// A misspelt "hidden" must stop the indexer, not show the lesson.
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: more than one JSON value", path)
	}
	return nil
}

func (f *SettingsFile) check() error {
	if f.CheckedAt.IsZero() {
		return errors.New("checked_at is missing")
	}
	for i, s := range f.Runs {
		for _, id := range []string{s.RunID, s.CourseID, s.OrgID} {
			if !uuidPattern.MatchString(id) {
				return fmt.Errorf("run %d: %q is not an id", i+1, id)
			}
		}
		if s.Status == "" || s.AccessMode == "" {
			return fmt.Errorf("run %s: status or access_mode is missing", s.RunID)
		}
	}
	return nil
}

func (l *Lessons) check() error {
	if !uuidPattern.MatchString(l.RunID) {
		return fmt.Errorf("run_id %q is not an id", l.RunID)
	}
	if l.RevNo < 1 {
		return errors.New("rev_no is missing")
	}
	if l.Language == "" {
		l.Language = "english"
	}
	if len(l.Items) == 0 {
		return errors.New("there are no items")
	}
	seen := map[string]bool{}
	for _, it := range l.Items {
		if it.ItemID == "" || it.Kind == "" || strings.TrimSpace(it.Title) == "" {
			return fmt.Errorf("item %q: item_id, title or kind is missing", it.ItemID)
		}
		if seen[it.ItemID] {
			return fmt.Errorf("item %s is there twice", it.ItemID)
		}
		seen[it.ItemID] = true
		for n, u := range it.Units {
			if !slices.Contains(modalities, u.Modality) {
				return fmt.Errorf("item %s, unit %d: unknown modality %q", it.ItemID, n+1, u.Modality)
			}
			var anchor map[string]any
			if json.Unmarshal(u.Anchor, &anchor) != nil || len(anchor) == 0 {
				return fmt.Errorf("item %s, unit %d: the anchor is not a place, such as {\"slide\": 4}", it.ItemID, n+1)
			}
			if strings.TrimSpace(u.Text) == "" {
				return fmt.Errorf("item %s, unit %d: there is no text", it.ItemID, n+1)
			}
		}
	}
	return nil
}
