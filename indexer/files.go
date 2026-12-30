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
			note = strings.TrimPrefix(note+"; it is damaged, and text may be missing: "+damage, "; ")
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

// capped keeps at most max bytes. What does not fit is dropped, and with fail the
// program that writes it is stopped. The buffer is not embedded: io.Copy would find its
// ReadFrom and go around Write.
type capped struct {
	buf  bytes.Buffer
	max  int
	fail bool
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	fits := min(len(p), c.max-c.buf.Len())
	c.buf.Write(p[:fits])
	if fits < len(p) {
		c.over = true
		if c.fail {
			return fits, errTooMuch
		}
	}
	return len(p), nil
}

// pdfPages returns the text of each page, in the order of reading, and the first thing
// that is wrong with the file, if pdftotext could go on.
func pdfPages(ctx context.Context, f io.ReadSeeker) (pages []string, damage string, err error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	text, problems, err := poppler(ctx, f, maxText, "pdftotext", "-enc", "UTF-8", "-eol", "unix", "-", "-")
	if err != nil {
		return nil, "", err
	}
	// Every page ends with a form feed, so there is nothing after the last one.
	pages = strings.Split(text, "\f")
	pages = pages[:len(pages)-1]

	// pdftotext leaves out a page that is damaged, and every later match would open the
	// wrong page. So the number of pages has to be the one that the file states.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	about, _, err := poppler(ctx, f, 1<<20, "pdfinfo", "-")
	if err != nil {
		return nil, "", err
	}
	m := pageCount.FindStringSubmatch(about)
	if m == nil || m[1] != strconv.Itoa(len(pages)) {
		return nil, "", fmt.Errorf("it is damaged: %d pages can be read, and it does not state the same number", len(pages))
	}
	for line := range strings.Lines(problems) {
		if strings.Contains(line, "Error") {
			damage = strings.TrimSpace(line)
			break
		}
	}
	return pages, damage, nil
}

var pageCount = regexp.MustCompile(`(?m)^Pages:\s+(\d+)$`)

// poppler runs a program of Poppler, which gets the file as its input and no path. It
// returns what the program wrote, and its complaints.
func poppler(ctx context.Context, f io.Reader, limit int, name string, args ...string) (text, problems string, err error) {
	out, problem := &capped{max: limit, fail: true}, &capped{max: 1 << 20}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = f, out, problem
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", "", fmt.Errorf("%s is not installed. It is in the package poppler-utils", name)
	case out.over:
		return "", "", errTooMuch
	case ctx.Err() != nil:
		return "", "", fmt.Errorf("reading it took too long: %w", ctx.Err())
	case err != nil:
		return "", "", fmt.Errorf("%s cannot read it, it may be damaged or need a password: %w %s", name, err, strings.TrimSpace(problem.buf.String()[:min(problem.buf.Len(), 500)]))
	}
	return out.buf.String(), problem.buf.String(), nil
}

// pageUnits makes a unit of each page, so that a match knows its page. note names the
// pages that have no text, such as scanned ones.
func pageUnits(pages []string, slides bool) (units []Unit, note string) {
	lines := make([][]string, len(pages))
	for i, p := range pages {
		lines[i] = strings.Split(clean(p), "\n")
	}
	dropPageNumbers(lines)
	var head string
	if !slides { // the title of a slide may well be on the next one too
		head = dropHeads(lines)
		dropPageNumbers(lines) // those that were behind a head
	}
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
	var notes []string
	if len(empty) > 0 {
		notes = append(notes, "no text on page "+strings.Join(empty, ", "))
	}
	if head != "" {
		notes = append(notes, fmt.Sprintf("running heads or feet left out after the first, such as %q", head))
	}
	return units, strings.Join(notes, "; ")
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
// the pages on at least half of them, so that a number of the text itself stays.
func dropPageNumbers(pages [][]string) {
	if len(pages) < fewPages {
		return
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
			}
		}
	}
}

// dropHeads takes out running heads and feet: a line of its own at the edge of a page,
// word for word the same on page after page, or on every second one as in a book. The
// first one stays. Without this they would be found on every page. It returns one that
// it took out, so that somebody can see it.
func dropHeads(pages [][]string) (example string) {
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
			example = max(example, head) // max, so that it is the same each time
		}
	}
	return example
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
