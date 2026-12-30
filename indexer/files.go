package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	maxFile = 200 << 20 // the largest lesson file that is read _(assumed)_
	maxText = 50 << 20  // the most text of one file _(assumed)_
	maxTime = 2 * time.Minute
)

// readFiles fills in the units of the items that name a file. The files are in the
// folder of the lessons file, or below it. It returns what a person should know, such
// as pages that have no text.
func (l *Lessons) readFiles(ctx context.Context, dir string) (notes []string, err error) {
	// The root keeps "..", absolute paths and links from leading out of the folder.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for i := range l.Items {
		it := &l.Items[i]
		if it.File == "" {
			continue
		}
		if len(it.Units) > 0 {
			return nil, fmt.Errorf("item %s: give a file or units, not both", it.ItemID)
		}
		note, err := it.readFile(ctx, root)
		if err != nil {
			return nil, fmt.Errorf("item %s: %s: %w", it.ItemID, it.File, err)
		}
		if note != "" {
			notes = append(notes, fmt.Sprintf("item %s: %s: %s", it.ItemID, it.File, note))
		}
	}
	return notes, nil
}

func (it *Item) readFile(ctx context.Context, root *os.Root) (note string, err error) {
	f, err := root.Open(filepath.FromSlash(it.File))
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a file")
	}
	if info.Size() > maxFile {
		return "", fmt.Errorf("larger than %d MB", maxFile>>20)
	}
	switch strings.ToLower(filepath.Ext(it.File)) {
	case ".pdf":
		pages, err := pdfPages(ctx, f)
		if err != nil {
			return "", err
		}
		it.Units, note = pageUnits(pages, it.Kind == "slides")
	case ".vtt", ".srt":
		b, err := io.ReadAll(io.LimitReader(f, maxText+1))
		if err != nil {
			return "", err
		}
		if len(b) > maxText {
			return "", errTooMuch
		}
		cues, err := readCues(string(b))
		if err != nil {
			return "", err
		}
		it.Units = cueUnits(cues)
	default:
		return "", errors.New("only .pdf, .vtt and .srt files can be read")
	}
	if len(it.Units) == 0 {
		return "", errors.New("there is no text in it. A scanned document needs text recognition first")
	}
	return note, nil
}

var errTooMuch = fmt.Errorf("more than %d MB of text", maxText>>20)

// capped keeps at most max bytes, and fails after that. The program that writes to it
// is then stopped.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > c.max {
		return 0, errTooMuch
	}
	return c.Buffer.Write(p)
}

// pdfPages returns the text of each page, in the order of reading. It runs pdftotext of
// Poppler, which gets the file as its input and no path.
func pdfPages(ctx context.Context, f io.Reader) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	out := &capped{max: maxText}
	problem := &tail{max: 2000}
	cmd := exec.CommandContext(ctx, "pdftotext", "-q", "-enc", "UTF-8", "-eol", "unix", "-", "-")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = f, out, problem
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, errors.New("pdftotext is not installed. It is in the package poppler-utils")
	case errors.Is(err, errTooMuch):
		return nil, errTooMuch
	case ctx.Err() != nil:
		return nil, fmt.Errorf("reading it took too long: %w", ctx.Err())
	case err != nil:
		return nil, fmt.Errorf("pdftotext cannot read it, it may be damaged or need a password: %w %s", err, strings.TrimSpace(problem.String()))
	}
	// Every page ends with a form feed, so there is nothing after the last one.
	pages := strings.Split(out.String(), "\f")
	return pages[:len(pages)-1], nil
}

// tail keeps the first max bytes and drops the rest.
type tail struct {
	bytes.Buffer
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.Buffer.Write(p[:min(len(p), t.max-t.Len())])
	return len(p), nil
}

// pageUnits makes a unit of each page, so that a match knows its page. note names the
// pages that have no text, such as scanned ones.
func pageUnits(pages []string, slides bool) (units []Unit, note string) {
	lines := make([][]string, len(pages))
	for i, p := range pages {
		lines[i] = strings.Split(clean(p), "\n")
	}
	dropRepeated(lines)
	var empty []string
	for i := range lines {
		n := i + 1
		text := joinHyphens(lines[i])
		if !hasLetter(text) {
			empty = append(empty, fmt.Sprint(n))
			continue
		}
		u := Unit{Modality: "pdf", Text: text, source: "pdftotext"}
		place := map[string]int{"page_start": n, "page_end": n}
		if slides {
			u.Modality, place = "slides", map[string]int{"slide": n}
		}
		u.Anchor, _ = json.Marshal(place)
		units = append(units, u)
	}
	if len(empty) > 0 {
		note = "no text on page " + strings.Join(empty, ", ")
	}
	return units, note
}

// ligatures are letters that some fonts draw as one sign. Nobody types them in a search.
var ligatures = strings.NewReplacer("\uFB00", "ff", "\uFB01", "fi", "\uFB02", "fl",
	"\uFB03", "ffi", "\uFB04", "ffl", "\uFB05", "st", "\uFB06", "st", "\u00AD", "")

// clean takes out what is not text. The database cannot store a zero byte.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ligatures.Replace(s))
}

// dropRepeated takes out running heads and feet, and page numbers: the first or last
// two lines of a page that are on most pages, apart from the numbers in them. Without
// this they would be in the middle of the text, and be found on every page.
func dropRepeated(pages [][]string) {
	if len(pages) < 4 {
		return // too few to tell a running head from a title
	}
	edges := func(lines []string) (at []int) {
		var full []int
		for i, l := range lines {
			if strings.TrimSpace(l) != "" {
				full = append(full, i)
			}
		}
		if len(full) <= 4 {
			return nil // a short page, such as a slide: all of it may matter
		}
		return append(full[:2:2], full[len(full)-2:]...)
	}
	count := map[string]int{}
	for _, lines := range pages {
		seen := map[string]bool{}
		for _, i := range edges(lines) {
			if k := withoutNumbers(lines[i]); !seen[k] {
				seen[k] = true
				count[k]++
			}
		}
	}
	for _, lines := range pages {
		for _, i := range edges(lines) {
			if count[withoutNumbers(lines[i])] > len(pages)/2 {
				lines[i] = ""
			}
		}
	}
}

// withoutNumbers makes "Page 3 of 9" and "Page 4 of 9" the same.
func withoutNumbers(line string) string {
	var b strings.Builder
	digit := false
	for _, r := range strings.Join(strings.Fields(line), " ") {
		if unicode.IsDigit(r) {
			if !digit {
				b.WriteByte('#')
			}
			digit = true
			continue
		}
		digit = false
		b.WriteRune(r)
	}
	return b.String()
}

// joinHyphens puts a word together that was split at the end of a line.
func joinHyphens(lines []string) string {
	var b strings.Builder
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if i+1 < len(lines) {
			word, ok := strings.CutSuffix(l, "-")
			next := []rune(strings.TrimSpace(lines[i+1]))
			r := []rune(word)
			if ok && len(r) > 0 && unicode.IsLower(r[len(r)-1]) && len(next) > 0 && unicode.IsLower(next[0]) {
				b.WriteString(word)
				continue
			}
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}
