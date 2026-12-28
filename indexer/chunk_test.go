package main

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSentences(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"ends":                {"One. Two? Three! Four", "One.|Two?|Three!|Four"},
		"Hindi":               {"यह सही है। क्या यह सही है? श्लोक ॥ अंत।", "यह सही है।|क्या यह सही है?|श्लोक ॥|अंत।"},
		"danda on its own":    {"यह पहला है । यह दूसरा है ।", "यह पहला है ।|यह दूसरा है ।"},
		"Hindi, full stop":    {"यह सही है. डॉ. राव आए.", "यह सही है.|डॉ. राव आए."},
		"quotes and brackets": {`He said "stop." (Then he left.) “Why?” ‘No.’ [Yes!] End`, `He said "stop."|(Then he left.)|“Why?”|‘No.’|[Yes!]|End`},
		"decimals":            {"Pi is 3.14 or so. It is 3.14. Next.", "Pi is 3.14 or so.|It is 3.14.|Next."},
		"file names":          {"Open main.go now. Done.", "Open main.go now.|Done."},
		"initials":            {"C. V. Raman won. J.K. Rowling wrote.", "C. V. Raman won.|J.K. Rowling wrote."},
		"abbreviations":       {"See Fig. 3, e.g. the top (i.e. A) etc. and Dr. Rao vs. Mr. Das et al. today. End.", "See Fig. 3, e.g. the top (i.e. A) etc. and Dr. Rao vs. Mr. Das et al. today.|End."},
		"small letter":        {"Solve for x. Then stop.", "Solve for x.|Then stop."},
		"a list":              {"1. Open it. 2. Close it. a. Rest", "1. Open it.|2. Close it.|a. Rest"},
		"a year at the end":   {"It was 1998. Then it rained.", "It was 1998.|Then it rained."},
		"blank lines":         {"A title\n\nSome\ntext\r\n \t\r\nMore e.g.\n\n\n\nEnd", "A title|Some text|More e.g.|End"},
		"marks alone":         {"Wait . . . what ? ! Yes.", "Wait . . .|what ? !|Yes."},
		"only marks":          {"* * *", "* * *"},
		"spaces":              {" a\t b\u00a0c.\n d ", "a b c.|d"},
		"nothing":             {" \n\n ", ""},
	} {
		var got []string
		for _, s := range sentences(c.text) {
			got = append(got, strings.Join(s, " "))
		}
		want(t, name, strings.Join(got, "|"), c.want)
	}
}

// numbered makes a sentence of n words, no two alike.
func numbered(name string, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = fmt.Sprintf("%s%d", name, i)
	}
	return strings.Join(w, " ") + "."
}

func texts(ps []piece) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.text)
	}
	return out
}

func TestSplit(t *testing.T) {
	a, b, c, d := numbered("a", 100), numbered("b", 70), numbered("c", 20), numbered("d", 10)
	for name, x := range map[string]struct {
		text string
		want []string
	}{
		"fits":                      {"One two. Three.", []string{"One two. Three."}},
		"nothing":                   {" ", nil},
		"repeats whole sentences":   {a + " " + c + " " + d + "\n\n" + b, []string{a + " " + c + " " + d, c + " " + d + " " + b}},
		"but not more than 30":      {a + " " + b + " " + d + " " + c + " " + d, []string{a + " " + b + " " + d, d + " " + c + " " + d}},
		"or none, if it is longer":  {a + " " + b + " " + c, []string{a + " " + b, c}},
		"and only if the next fits": {c + " " + d + " " + numbered("e", 165), []string{c + " " + d, d + " " + numbered("e", 165)}},
	} {
		checkSplit(t, x.text)
		if got := texts(split(x.text)); !slices.Equal(got, x.want) {
			t.Errorf("%s: got %q", name, got)
		}
	}

	// No punctuation, as in captions, and a sentence that is too long: by words.
	captions := strings.TrimSuffix(numbered("w", 400), ".")
	got := texts(split("Hello. " + captions + ". Bye."))
	words := strings.Fields(captions)
	want(t, "captions", strings.Join(got, "|"), strings.Join([]string{"Hello.", strings.Join(words[:180], " "),
		strings.Join(words[150:330], " "), strings.Join(words[300:], " ") + ".", "Bye."}, "|"))
	want(t, "180 and 181 words", fmt.Sprint(len(split(numbered("w", 180))), len(split(numbered("w", 181)))), "1 2")
}

func TestPassages(t *testing.T) {
	p := split("Short one. " + strings.TrimSpace(strings.Repeat("abcd ", 41)) + ". Last one.")
	// 205 characters: two halves, not 199 and a rest of five.
	want(t, "passages", strings.Join(p[0].passages, "|"), "Short one.|"+strings.TrimSpace(strings.Repeat("abcd ", 21))+"|"+
		strings.TrimSpace(strings.Repeat("abcd ", 20))+".|Last one.")
	for name, text := range map[string]string{
		"a long word":            "see " + strings.Repeat("é", 450) + " there",
		"no spaces":              strings.Repeat("信号", 1000),
		"Hindi with no spaces":   strings.Repeat("की", 300),
		"only signs":             strings.Repeat("\u0301", 500),
		"200 characters":         strings.Repeat("é", 200),
		"201 characters":         strings.Repeat("é", 201),
		"a space at the 200th":   strings.Repeat("a", 200) + " " + strings.Repeat("b", 200),
		"a space at the 199th":   strings.Repeat("a", 199) + " " + strings.Repeat("b", 200),
		"not valid UTF-8":        "ab\xff\xfe " + strings.Repeat("\xe0\xa4", 300),
		"a short word, a longer": "a " + strings.Repeat("b", 201),
	} {
		t.Run(name, func(t *testing.T) { checkSplit(t, text) })
	}
	want(t, "200 characters are one passage", strings.Join(passages([]string{strings.Repeat("é", 200)}), "|"), strings.Repeat("é", 200))
	for _, s := range split("अ" + strings.Repeat("की", 300))[0].passages {
		if strings.HasPrefix(s, "ी") {
			t.Errorf("a passage starts with a sign: %q", s)
		}
	}
}

// checkSplit checks what must be true of every text.
func checkSplit(t *testing.T, text string) {
	t.Helper()
	words := strings.Fields(strings.ToValidUTF8(text, "\uFFFD"))
	// Where the pieces so far can end in the words. More than one place is possible
	// when words are alike.
	ends := map[int]bool{0: true}
	for _, p := range split(text) {
		w := strings.Fields(p.text)
		if len(w) == 0 || len(w) > chunkWords || p.text != strings.Join(w, " ") || !utf8.ValidString(p.text) {
			t.Fatalf("a bad piece of %d words: %q", len(w), p.text)
		}
		next := map[int]bool{}
		for e := range ends {
			for back := 0; back <= overlapWords && back <= e && back < len(w); back++ {
				if from := e - back; from+len(w) <= len(words) && slices.Equal(words[from:from+len(w)], w) {
					next[from+len(w)] = true
				}
			}
		}
		if len(next) == 0 {
			t.Fatalf("words were lost, repeated or moved at %q", p.text)
		}
		ends = next
		for _, s := range p.passages {
			if n := utf8.RuneCountInString(s); n < 1 || n > passageRunes || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
				t.Fatalf("a bad passage of %d characters: %q", n, s)
			}
		}
		if strings.ReplaceAll(strings.Join(p.passages, ""), " ", "") != strings.ReplaceAll(p.text, " ", "") {
			t.Fatalf("the passages are not the text %q: %q", p.text, p.passages)
		}
	}
	if !ends[len(words)] {
		t.Fatal("the last words were lost")
	}
}

func TestSplitRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	marks := []string{".", "?", "!", "।", ".\"", "?)", " ॥", "\n\n", ".\n\n", "\r\n\r\n", " e.g.", " 3.14", " Dr.", ",", " .", " " + strings.Repeat("ऄि", 150)}
	for range 2000 {
		var b strings.Builder
		often := 1 + r.IntN(400) // one mark in so many words
		for i := range r.IntN(900) {
			fmt.Fprintf(&b, "w%d", i)
			if r.IntN(often) == 0 {
				b.WriteString(marks[r.IntN(len(marks))])
			}
			b.WriteString([]string{" ", "  ", "\n", "\t"}[r.IntN(4)])
		}
		checkSplit(t, b.String())
	}
}

func FuzzSplit(f *testing.F) {
	for _, s := range []string{"One. Two.", "यह है । वह है॥", "a\r\n\r\nb", ". . .", "\xff. x", strings.Repeat("a ", 400), strings.Repeat("é", 401)} {
		f.Add(s)
	}
	f.Fuzz(checkSplit)
}
