package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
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
	// Without O_NONBLOCK, opening a named pipe would wait for ever.
	f, err := root.OpenFile(filepath.FromSlash(it.File), os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
		pages, damage, err := pdfPages(ctx, f)
		if err != nil {
			return "", err
		}
		it.Units, note = pageUnits(pages, it.Kind == "slides")
		if damage != "" {
			note = strings.TrimPrefix(note+"; it is damaged, and text may be missing or wrong: "+damage, "; ")
		}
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

// capped keeps the first max bytes and drops the rest. The buffer is not embedded:
// io.Copy would find its ReadFrom and go around Write.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	c.buf.Write(p[:min(len(p), c.max-c.buf.Len())])
	return len(p), nil
}

// pdfPages returns the text of each page, in the order of reading, and the first thing
// that is wrong with the file, if pdftotext could go on.
func pdfPages(ctx context.Context, f io.ReadSeeker) (pages []string, damage string, err error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	// As plain text, pdftotext takes every minus at the end of a line for a hyphen, and
	// makes "AB" of the marks "A-" and "B". With this option it keeps them.
	words := &pageWriter{max: maxText}
	problems, err := poppler(ctx, f, words, "pdftotext", "-enc", "UTF-8", "-bbox-layout", "-", "-")
	if words.size > words.max {
		return nil, "", errTooMuch
	}
	if err != nil {
		return nil, "", err
	}
	for i := range words.pages {
		pages = append(pages, words.pages[i].String())
	}

	// For a page that is damaged, pdftotext repeats the one before it here, and as plain
	// text leaves it out. There every page ends with a form feed, so they can be counted.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	var plain feeds
	if _, err := poppler(ctx, f, &plain, "pdftotext", "-q", "-", "-"); err != nil {
		return nil, "", err
	}
	if int(plain) != len(pages) {
		return nil, "", fmt.Errorf("it is damaged: only %d of %d pages can be read", int(plain), len(pages))
	}
	for line := range strings.Lines(problems) {
		if strings.Contains(line, "Error") {
			damage = strings.TrimSpace(line)
			break
		}
	}
	return pages, damage, nil
}

// feeds counts form feeds.
type feeds int

func (n *feeds) Write(p []byte) (int, error) {
	*n += feeds(bytes.Count(p, []byte("\f")))
	return len(p), nil
}

// pageWriter reads what pdftotext -bbox-layout writes: a tag on each line, and every word
// with its place. It keeps the words, with an empty line after each block of text.
type pageWriter struct {
	pages []strings.Builder
	rest  []byte // the start of a line that is not complete yet
	size  int
	max   int
}

func (w *pageWriter) Write(p []byte) (int, error) {
	w.rest = append(w.rest, p...)
	for {
		end := bytes.IndexByte(w.rest, '\n')
		if end < 0 {
			break
		}
		line := bytes.TrimSpace(w.rest[:end])
		if bytes.HasPrefix(line, []byte("<word ")) && !bytes.HasSuffix(line, []byte("</word>")) {
			// A line break in the word itself.
			w.rest[end] = ' '
			continue
		}
		w.rest = w.rest[end+1:]
		text := ""
		switch {
		case bytes.HasPrefix(line, []byte("<page ")):
			w.pages = append(w.pages, strings.Builder{})
		case bytes.HasPrefix(line, []byte("<word ")):
			_, word, _ := strings.Cut(strings.TrimSuffix(string(line), "</word>"), ">")
			text = html.UnescapeString(word) + " "
		case bytes.Equal(line, []byte("</line>")), bytes.Equal(line, []byte("</block>")):
			text = "\n"
		}
		if text != "" && len(w.pages) > 0 {
			w.pages[len(w.pages)-1].WriteString(text)
		}
		w.size += len(text)
		if w.size > w.max {
			return 0, errTooMuch
		}
	}
	if len(w.rest) > w.max {
		w.size = w.max + 1
		return 0, errTooMuch
	}
	return len(p), nil
}

// poppler runs a program of Poppler, which gets the file as its input and no path. It
// returns the complaints of the program.
func poppler(ctx context.Context, f io.Reader, out io.Writer, name string, args ...string) (problems string, err error) {
	problem := &capped{max: 1 << 20}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = f, out, problem
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", fmt.Errorf("%s is not installed. It is in the package poppler-utils", name)
	case ctx.Err() != nil:
		return "", fmt.Errorf("reading it took too long: %w", ctx.Err())
	case err != nil:
		return "", fmt.Errorf("%s cannot read it, it may be damaged or need a password: %w %s", name, err, strings.TrimSpace(problem.buf.String()[:min(problem.buf.Len(), 500)]))
	}
	return problem.buf.String(), nil
}

// pageUnits makes a unit of each page, so that a match knows its page. note names the
// pages that have no text, such as scanned ones.
func pageUnits(pages []string, slides bool) (units []Unit, note string) {
	lines := make([][]string, len(pages))
	for i, p := range pages {
		lines[i] = strings.Split(clean(p), "\n")
	}
	known := map[string]bool{}
	for _, page := range lines {
		for _, l := range page {
			for _, w := range hyphened.FindAllString(l, -1) {
				known[strings.ToLower(w)] = true
			}
		}
	}
	numbers := dropPageNumbers(lines)
	var heads []string
	if !slides { // the title of a slide may well be on the next one too
		heads = dropHeads(lines)
		numbers += dropPageNumbers(lines) // those that were behind a head
	}
	var empty []string
	for i := range lines {
		n := i + 1
		text := joinHyphens(lines[i], known)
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
	var notes []string
	if len(empty) > 0 {
		notes = append(notes, "no text on page "+strings.Join(empty, ", "))
	}
	if numbers > 0 {
		notes = append(notes, fmt.Sprintf("%d page numbers left out", numbers))
	}
	if len(heads) > 0 {
		notes = append(notes, fmt.Sprintf("running heads or feet, left out after the first: %q", heads))
	}
	return units, strings.Join(notes, "; ")
}

// ligatures are letters that some fonts draw as one sign. Nobody types them in a search.
var ligatures = strings.NewReplacer("\uFB00", "ff", "\uFB01", "fi", "\uFB02", "fl",
	"\uFB03", "ffi", "\uFB04", "ffl", "\uFB05", "st", "\uFB06", "st", "\u00AD", "")

var softHyphen = regexp.MustCompile(`\x{00AD}[ \t]*\n`)

// clean takes out what is not text. The database cannot store a zero byte.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	// A soft hyphen at the end of a line splits a word, and shows nowhere else.
	s = softHyphen.ReplaceAllString(s, "-\n")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ligatures.Replace(s))
}

// Fewer pages than this are too few to tell a running head from a title.
const fewPages = 4

// pageNumber is a line with nothing but a page number, such as "12", "- 12 -",
// "Page 12" or "12 / 40". "12." is the number of a question.
var pageNumber = regexp.MustCompile(`(?i)^[\s|\p{Pd}]*(?:page|slide)?\s*(\d{1,4})\s*(?:(?:of|/)\s*\d{1,4})?[\s|\p{Pd}]*$`)

// edge is the first or the last line of a page that is not blank, or -1.
func edge(lines []string, last bool) int {
	for i := range lines {
		if last {
			i = len(lines) - 1 - i
		}
		if strings.TrimSpace(lines[i]) != "" {
			return i
		}
	}
	return -1
}

// dropPageNumbers takes out the page numbers in the first or last line. They must count
// the pages on at least half of them, so that a number of the text itself stays. It
// returns how many it took out.
func dropPageNumbers(pages [][]string) (dropped int) {
	if len(pages) < fewPages {
		return 0
	}
	for _, last := range []bool{false, true} {
		at, offset, count := make([]int, len(pages)), make([]int, len(pages)), map[int]int{}
		for p, lines := range pages {
			at[p] = -1
			if i := edge(lines, last); i >= 0 {
				m := pageNumber.FindStringSubmatch(lines[i])
				if m == nil {
					continue
				}
				// Numbers far ahead of the pages are something else, such as years.
				if n, _ := strconv.Atoi(m[1]); n-p <= 1000 {
					at[p], offset[p] = i, n-p
					count[n-p]++
				}
			}
		}
		for p, i := range at {
			if i >= 0 && count[offset[p]]*2 >= len(pages) {
				pages[p][i] = ""
				dropped++
			}
		}
	}
	return dropped
}

// dropHeads takes out running heads and feet: a line of its own at the edge of a page,
// word for word the same on page after page, or on every second one as in a book. The
// first one stays. Without this they would be found on every page. It returns the
// lines that it took out, so that somebody can see them.
func dropHeads(pages [][]string) (heads []string) {
	for _, last := range []bool{false, true} {
		on := map[string][]int{} // the pages of each line
		at := make([]int, len(pages))
		for p, lines := range pages {
			i := edge(lines, last)
			next := i + 1
			if last {
				next = i - 1
			}
			// Text of the page itself has no blank line there.
			if i < 0 || !strings.ContainsFunc(lines[i], unicode.IsLetter) || next >= 0 && next < len(lines) && strings.TrimSpace(lines[next]) != "" {
				continue
			}
			at[p] = i
			head := strings.TrimSpace(lines[i])
			on[head] = append(on[head], p)
		}
		for head, ps := range on {
			// On nearly all pages from its first to its last. An answer such as
			// "True" comes back too, but with others in between.
			span := ps[len(ps)-1] - ps[0] + 1
			second := !slices.ContainsFunc(ps, func(p int) bool { return (p-ps[0])%2 != 0 })
			if second {
				span = (span + 1) / 2
			}
			if len(ps) < fewPages || len(ps)*10 < span*9 {
				continue
			}
			for _, p := range ps[1:] {
				pages[p][at[p]] = ""
			}
			heads = append(heads, head)
		}
	}
	slices.Sort(heads)
	return slices.Compact(heads)
}

var (
	hyphened  = regexp.MustCompile(`\p{L}+(?:-\p{L}+)+`)
	lineEnd   = regexp.MustCompile(`(\p{L}*\p{Ll}{2})-$`)
	lineStart = regexp.MustCompile(`^\p{Ll}{2}\p{L}*`)
)

// joinHyphens puts a word together that was split at the end of a line. known are the
// words that the file writes with a hyphen elsewhere, and those keep it. After a single
// letter it is no split word, but a mark or code, such as "b-".
func joinHyphens(lines []string, known map[string]bool) string {
	var b strings.Builder
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if i+1 < len(lines) {
			end, start := lineEnd.FindStringSubmatch(l), lineStart.FindString(strings.TrimSpace(lines[i+1]))
			if end != nil && start != "" {
				if !known[strings.ToLower(end[1]+"-"+start)] {
					l = strings.TrimSuffix(l, "-")
				}
				b.WriteString(l)
				continue
			}
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}
