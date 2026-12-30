package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// A minus at the end of a line is no hyphen.
	write(t, dir, "marks.pdf", pdf([]string{"Marks:", "O-", "A-", "B+", "n--", "x = a -", "b;", "pre-", "1990 <b> &amp; R&D"}))
	got, _, err = read(t, dir, "marks.pdf", "pdf")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "marks", got, `pdf{"page_end":1,"page_start":1} Marks: O- A- B+ n-- x = a - b; pre- 1990 <b> &amp; R&D`)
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
	many := func(format string, slides bool) string {
		var pages []string
		for i := 1; i <= 6; i++ {
			pages = append(pages, strings.ReplaceAll(format, "#", fmt.Sprint(i)))
		}
		units, _ := pageUnits(pages, slides)
		return strings.Join(strings.Fields(units[2].Text), " ")
	}
	want(t, "heads and page numbers", many("Signals, Unit 2\n\nBody #.\nMore.\nSignals, Unit 2 again.\n\nPage # of 6\n", false),
		"Body 3. More. Signals, Unit 2 again.")
	want(t, "number above the head", many("- # -\n\nSignals\n\nBody #.\n\nDSAI\n\n#\n", false), "Body 3.")
	// What only looks like a head stays.
	for _, page := range []string{
		"Question #\n\nWhy?\n\nAnswer: 10#",
		"Student # 4 5\nStudent 2# 4 5\nStudent 3# 4 5",
		"Step #: heat to 120 degrees\n\nWait.\n\nThe total was # million rupees.",
		"int f#() {\n\nreturn x;\n}",
		"7\n\nis the answer to #\n\n42",
		"#.\n\nWhy # times?",
		"202#\n\nWhat happened to # people.",
	} {
		want(t, "kept", many(page, false), strings.Join(strings.Fields(strings.ReplaceAll(page, "#", "3")), " "))
	}
	var quiz []string
	for i, a := range strings.Split("BBCABCCBB", "") {
		quiz = append(quiz, fmt.Sprintf("True\n\nQuestion %d\n\nAnswer: %s", i, a))
	}
	quiz[4] = "False" + quiz[4][4:]
	quiz[7] = "False" + quiz[7][4:]
	units, note := pageUnits(quiz, false)
	for i, u := range units {
		want(t, "answers", u.Text, quiz[i]+"\n")
	}
	want(t, "note", note, "")
	var book []string
	for i := range 10 {
		book = append(book, []string{"Signals", "1. Sampling"}[i%2]+fmt.Sprintf("\n\nText %c", 'a'+i))
	}
	units, note = pageUnits(book, false)
	want(t, "heads of a book", strings.Join(strings.Fields(units[1].Text+units[8].Text+units[9].Text), " "), "1. Sampling Text b Text i Text j")
	want(t, "note on heads", note, `running heads or feet, left out after the first: ["1. Sampling" "Signals"]`)
	want(t, "title of slides", many("Loops\n\nBody #\n\n#", true), "Loops Body 3")
	units, _ = pageUnits([]string{"Signals\n\na", "Signals\n\nb", "Signals\n\nc", "Signals\n\nd"}, false)
	want(t, "the first one stays", units[0].Text+units[1].Text, "Signals\n\na\n\n\nb\n")
	units, _ = pageUnits([]string{"a\n\n1", "b\n\n2", "c\n\n3"}, false)
	want(t, "three pages are too few", units[2].Text, "c\n\n3\n")
}

func TestLimits(t *testing.T) {
	needsPDF(t)
	c := &capped{max: 10}
	if _, err := io.Copy(c, struct{ io.Reader }{strings.NewReader("more than ten")}); err != nil || c.buf.String() != "more than " {
		t.Errorf("kept %q, %v", c.buf.String(), err)
	}
	w := &pageWriter{max: 1000}
	long := bytes.NewReader(pdf(slices.Repeat([]string{"many words"}, 50), slices.Repeat([]string{"many words"}, 50)))
	if _, err := poppler(t.Context(), long, w, "pdftotext", "-bbox-layout", "-", "-"); err == nil || w.size <= w.max || w.size > 1100 {
		t.Errorf("too much text: %d, %v", w.size, err)
	}
	// A page is missing, so the later ones would have the wrong number.
	bad := bytes.Replace(pdf([]string{"one"}, []string{"two"}, []string{"three"}), []byte("/Kids [4 0 R 6 0 R"), []byte("/Kids [4 0 R 0 0 R"), 1)
	if got, _, err := pdfPages(t.Context(), bytes.NewReader(bad)); err == nil {
		t.Errorf("a damaged file was read: %q", got)
	}
	dir := t.TempDir()
	// The text of one page cannot be read in full. The rest can, and somebody is told.
	write(t, dir, "hurt.pdf", bytes.Replace(pdf([]string{"one"}, []string{"two"}), []byte("(two) Tj"), []byte("(two) ]]"), 1))
	if got, notes, err := read(t, dir, "hurt.pdf", "pdf"); err != nil || !strings.Contains(got, "one") || !strings.Contains(strings.Join(notes, ""), "damaged") {
		t.Errorf("hurt: %q, %q, %v", got, notes, err)
	}
	if err := exec.Command("mkfifo", filepath.Join(dir, "pipe.pdf")).Run(); err != nil {
		t.Skip("needs mkfifo")
	}
	if _, _, err := read(t, dir, "pipe.pdf", "pdf"); err == nil || !strings.Contains(err.Error(), "not a file") {
		t.Errorf("a pipe: %v", err)
	}
}

func TestClean(t *testing.T) {
	want(t, "clean", clean("a\x00b \uFB01eld\r\nco\u00ADop \xff"), "ab field\ncoop \uFFFD")
	want(t, "soft hyphen", joinHyphens(strings.Split(clean("charac\u00AD \nteristic"), "\n"), nil), "characteristic\n")
	want(t, "hyphens", joinHyphens([]string{"a sam-", "pled X-", "Ray, 3-", "4 and x -", "yes", "b-", "and e-", "mail, end-"}, nil),
		"a sampled X-\nRay, 3-\n4 and x -\nyes\nb-\nand e-\nmail, end-\n")
	units, _ := pageUnits([]string{"It is well-\nknown, non-\nuniform and sam-\npled.", "Well-known."}, false)
	want(t, "words with a hyphen", units[0].Text, "It is well-known, nonuniform and sampled.\n")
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

	units := cueUnits([]cue{{1, 30, "long"}, {2, 4, "short"}})
	want(t, "the latest end", string(units[0].Anchor), `{"t_end":30,"t_start":1}`)

	write(t, dir, "talk.srt", []byte("1\r\n00:00:01,000 --> 00:00:02,000\r\nIn the year\r\n1998\r\n\r\n2\r\n00:00:02,000 --> 00:00:03,000\r\nit began.\r\n"))
	got, _, err = read(t, dir, "talk.srt", "video")
	if err != nil {
		t.Fatal(err)
	}
	want(t, "srt", got, `video{"t_end":3,"t_start":1} In the year 1998 it began.`)

	for _, bad := range []string{"00:05.000 --> 00:01.000\nBack in time.\n", "00:01.000 --> 00:02.000\nGood.\n\n00:03;000 -->\n", "0:0:3 --> 4\nBad.\n", "00:01.000 –> 00:02.000\nHi.\n",
		"99999999999999:00:01.000 --> 99999999999999:00:02.000\nLate.\n", "\xff\xfe0\x000\x00:\x00",
		"00:01.000 --> 00:02.000\nth\xe9or\xe8me\n", "-00:00:01.000 --> 00:00:02.000\nEarly.\n"} {
		if cues, err := readCues(bad); err == nil {
			t.Errorf("taken: %q as %v", bad, cues)
		}
	}
	// Made to be slow: it took 20 minutes when all lines were compared.
	many := strings.Repeat("a\n", 200000)
	start := time.Now()
	if _, err := readCues("00:01.000 --> 00:02.000\n" + many + "b\n\n00:02.000 --> 00:03.000\n" + many); err != nil || time.Since(start) > 10*time.Second {
		t.Errorf("many lines: %v, %v", time.Since(start), err)
	}
	for name, c := range map[string][2]string{
		"short times": {"1\n00:00:01,5-->00:00:02\nHello.\n", "1.5 Hello."},
		"YouTube": {"00:00:01.000 --> 00:00:03.000 align:start position:0%\n \nso<00:00:01.500><c> today</c>\n\n00:00:03.000 --> 00:00:03.010\nso today\n \n\n" +
			"00:00:03.010 --> 00:00:05.000\nso today\nwe<00:00:04.000><c> start</c>\n\n", "1 so today|3 |3.01 we start"},
		"three lines roll up":      {"00:01.000 --> 00:02.000\na\nb\nc\n\n00:02.000 --> 00:03.000\nb\nc\nd\n", "1 a b c|2 d"},
		"said again later":         {"00:01.000 --> 00:02.000\nRemember this.\n\n20:00.000 --> 20:02.000\nRemember this.\n", "1 Remember this.|1200 Remember this."},
		"no empty lines":           {"1\n00:00:01,000 --> 00:00:02,000\nOne.\n2\n00:00:02,000 --> 00:00:03,000\nTwo.\n", "1 One.|2 Two."},
		"out of order":             {"00:09.000 --> 00:10.000\nLate.\n\n00:01.000 --> 00:02.000\nEarly.\n", "1 Early.|9 Late."},
		"text after an empty line": {"1\n00:00:01,000 --> 00:00:05,000\nOpen it.\n\nThe Krebs cycle.\n\n2\n00:00:05,000 --> 00:00:06,000\n\nNext.\n", "1 Open it. The Krebs cycle.|5 Next."},
		"names and notes":          {"WEBVTT\n\nNOTE one\ntwo\n\nintro\n00:01.000 --> 00:02.000\nHello.\n\nNOTE three\n\nNOTED\n\nthe end\n00:02.000 --> 00:03.000\nBye.\n", "1 Hello. NOTED|2 Bye."},
		"out of order, equal":      {"00:09.000 --> 00:10.000\nNo.\n\n00:01.000 --> 00:02.000\nNo.\n", "1 No.|9 No."},
		"text before a time":       {"00:00:01,000 --> 00:00:02,000\nOne.\n\nMore.\n00:00:02,000 --> 00:00:03,000\nTwo.\n", "1 One. More.|2 Two."},
		"signs":                    {"1\r\r\n00:00:01,000 --> 00:00:02,000\r\r\n{\\an8}x &lt; 3, a=1&copy=2 &amp; c\r\r\n5 --> 10\r\r\n", "1 x < 3, a=1&copy=2 & c 5 --> 10"},
		"not a tag":                {"00:01.000 --> 00:02.000\na<b and c>d <i>so</i> x --> y\n", "1 a<b and c>d so x --> y"},
	} {
		cues, err := readCues(c[0])
		var got []string
		for _, q := range cues {
			got = append(got, fmt.Sprintf("%v %s", q.start, q.text))
		}
		if err != nil {
			t.Error(name, err)
		}
		want(t, name, strings.Join(got, "|"), c[1])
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
