package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pdf makes a PDF with the lines of each page.
func pdf(pages ...[]string) []byte {
	var b bytes.Buffer
	var at []int
	obj := func(format string, a ...any) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n"+format+"\nendobj\n", append([]any{len(at)}, a...)...)
	}
	b.WriteString("%PDF-1.4\n")
	kids := ""
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Count %d /Kids [%s] >>", len(pages), kids)
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, lines := range pages {
		obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Contents %d 0 R /Resources << /Font << /F 3 0 R >> >> >>", 5+2*i)
		text := "BT /F 12 Tf 14 TL 50 750 Td "
		for _, l := range lines {
			text += "(" + l + ") Tj T* "
		}
		text += "ET"
		obj("<< /Length %d >>\nstream\n%s\nendstream", len(text), text)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, xref)
	return b.Bytes()
}

func write(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// read reads one item, and returns its units as "anchor text", one in a line.
func read(t *testing.T, dir, file, kind string) (string, []string, error) {
	t.Helper()
	l := Lessons{Items: []Item{{ItemID: "one", Title: "One", Kind: kind, File: file}}}
	notes, err := l.readFiles(t.Context(), dir)
	var out []string
	for _, u := range l.Items[0].Units {
		out = append(out, u.Modality+string(u.Anchor)+" "+strings.Join(strings.Fields(u.Text), " "))
	}
	return strings.Join(out, "\n"), notes, err
}

func needsPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("needs pdftotext, of the package poppler-utils")
	}
}

func TestPDF(t *testing.T) {
	needsPDF(t)
	dir := t.TempDir()
	write(t, dir, "notes.pdf", pdf([]string{"A signal is sam-", "pled at a fixed rate."}, nil, []string{"Aliasing comes later."}))
	got, notes, err := read(t, dir, "notes.pdf", "pdf")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "pages", got, `pdf{"page_end":1,"page_start":1} A signal is sampled at a fixed rate.`+"\n"+
		`pdf{"page_end":3,"page_start":3} Aliasing comes later.`)
	want(t, "notes", strings.Join(notes, "; "), "item one: notes.pdf: no text on page 2")
	got, _, err = read(t, dir, "notes.pdf", "slides")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `slides{"slide":1} `) {
		t.Errorf("slides: %s", got)
	}
}

func TestFilesThatCannotBeRead(t *testing.T) {
	needsPDF(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(filepath.Join(in, "folder.pdf"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "secret.pdf", pdf([]string{"Not yours."}))
	write(t, in, "scan.pdf", pdf(nil, nil))
	write(t, in, "broken.pdf", []byte("%PDF-1.4 and no more"))
	write(t, in, "lesson.docx", []byte("PK"))
	write(t, in, "empty.vtt", []byte("WEBVTT\n\n"))
	if err := os.Symlink(filepath.Join(dir, "secret.pdf"), filepath.Join(in, "link.pdf")); err != nil {
		t.Fatal(err)
	}
	for file, part := range map[string]string{
		"scan.pdf":                       "no text in it",
		"broken.pdf":                     "cannot read it",
		"lesson.docx":                    "only .pdf",
		"empty.vtt":                      "no captions",
		"none.pdf":                       "no such file",
		"folder.pdf":                     "not a file",
		"../secret.pdf":                  "escapes",
		"link.pdf":                       "escapes",
		filepath.Join(dir, "secret.pdf"): "escapes",
	} {
		if got, _, err := read(t, in, file, "pdf"); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%s: got %q and error %v, want %q", file, got, err, part)
		}
	}
	l := Lessons{Items: []Item{{ItemID: "one", File: "scan.pdf", Units: []Unit{{Text: "x"}}}}}
	if _, err := l.readFiles(t.Context(), in); err == nil {
		t.Error("a file and units at once were taken")
	}
}

func TestRepeatedLines(t *testing.T) {
	var pages []string
	for i := 1; i <= 6; i++ {
		pages = append(pages, fmt.Sprintf("Signals, Unit 2\n\nFirst of %c.\nSecond line.\nSignals, Unit 2\nThird line of %c.\nLast of %c.\n\nPage %d of 6\n", 'a'+i, 'a'+i, 'a'+i, i))
	}
	units, _ := pageUnits(pages, false)
	want(t, "units", fmt.Sprint(len(units)), "6")
	want(t, "text", strings.Join(strings.Fields(units[1].Text), " "),
		"First of c. Second line. Signals, Unit 2 Third line of c. Last of c.")
	// Three pages are too few to know, and a short page keeps its title.
	units, _ = pageUnits(pages[:3], false)
	if !strings.Contains(units[0].Text, "Page 1") {
		t.Error("a line was dropped from three pages")
	}
	units, _ = pageUnits([]string{"Loops\nOne", "Loops\nTwo", "Loops\nThree", "Loops\nFour"}, true)
	want(t, "slide", units[3].Text, "Loops\nFour\n")
}

func TestClean(t *testing.T) {
	want(t, "clean", clean("a\x00b \uFB01eld\r\nco\u00ADop \xff"), "ab field\ncoop \uFFFD")
	want(t, "hyphens", joinHyphens([]string{"a well-", "known X-", "Ray, 3-", "4 and x -", "y", "end-"}), "a wellknown X-\nRay, 3-\n4 and x -\ny\nend-\n")
}

func TestCaptions(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "talk.vtt", []byte("\uFEFFWEBVTT Kind: captions\n\nNOTE not said\n\nSTYLE\n::cue { color: red }\n\n"+
		"intro\n00:01.500 --> 00:20.000 align:start\n<v Asha>A <b>signal</b> is</v>\nsampled &amp; stored.\n\n"+
		"00:20.000 --> 00:44.200\nsampled &amp; stored.\nThen it is sent.\n\n"+
		"00:44.200 --> 01:10.000\nAliasing is next, if x < 3 and y > 2.\n\n"+
		"01:00:00.000 --> 01:00:02.250\nThe end.\n"))
	got, _, err := read(t, dir, "talk.vtt", "video")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "vtt", got, `video{"t_end":45,"t_start":1} A signal is sampled & stored. Then it is sent.`+"\n"+
		`video{"t_end":70,"t_start":44} Aliasing is next, if x < 3 and y > 2.`+"\n"+
		`video{"t_end":3603,"t_start":3600} The end.`)

	write(t, dir, "talk.srt", []byte("1\r\n00:00:01,000 --> 00:00:02,000\r\nIn the year\r\n1998\r\n\r\n2\r\n00:00:02,000 --> 00:00:03,000\r\nit began.\r\n"))
	got, _, err = read(t, dir, "talk.srt", "video")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "srt", got, `video{"t_end":3,"t_start":1} In the year 1998 it began.`)

	if _, err := readCues("00:05.000 --> 00:01.000\nBack in time.\n"); err == nil {
		t.Error("a caption that ends before it starts was taken")
	}
}

// A lesson read from a PDF is found, and the match knows its page.
func TestIndexPDF(t *testing.T) {
	needsPDF(t)
	worker, app := open(t)
	dir := t.TempDir()
	write(t, dir, "notes.pdf", pdf([]string{"Nothing about it here."}, []string{"The Nyquist rate is twice the band."}))
	l := Lessons{RunID: runID, RevNo: 1, Course: "Signals", Items: []Item{{ItemID: "one", Title: "Notes", Kind: "pdf", File: "notes.pdf"}}}
	if _, err := l.readFiles(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if err := l.check(); err != nil {
		t.Fatal(err)
	}
	if _, err := putSettings(t.Context(), worker, set("running", 1, time.Now().Add(-48*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := indexLessons(t.Context(), worker, fake{}, l, false); err != nil {
		t.Fatal(err)
	}
	want(t, "found", find(t, app, "nyquist"), `one{"page_end": 2, "page_start": 2}`)
	var source string
	if err := worker.QueryRow(t.Context(), `SELECT DISTINCT generated_by ->> 'source' FROM search_unit`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	want(t, "source", source, "pdftotext")
}
