package main

import (
	"strings"
	"unicode"
)

const (
	chunkWords   = 180 // well below what the model can read _(assumed)_
	overlapWords = 30
	passageRunes = 200 // the most that search_passage takes, and a snippet shows
)

// piece is the text of one chunk, and its passages: what search shows of it.
type piece struct {
	text     string
	passages []string
}

// split cuts a text into pieces of whole sentences, at most chunkWords words each.
// Each piece repeats the last whole sentences of the one before, up to overlapWords
// words. A sentence that is too long for one piece, or a text with no punctuation, is
// cut between words, and each piece then repeats the last words of the one before.
func split(text string) []piece {
	var out []piece
	var now [][]string // the sentences of the next piece
	size := 0          // and their words
	flush := func() {
		if len(now) > 0 {
			out = append(out, newPiece(now))
		}
	}
	for _, s := range sentences(text) {
		if len(s) > chunkWords {
			flush()
			now, size = nil, 0
			for start := 0; ; start += chunkWords - overlapWords {
				end := min(start+chunkWords, len(s))
				out = append(out, newPiece([][]string{s[start:end]}))
				if end == len(s) {
					break
				}
			}
			continue
		}
		if size+len(s) > chunkWords {
			flush()
			// The new sentence must fit too. It did not fit after all of them, so at
			// least one is dropped here, and no piece is inside the next one.
			for size > overlapWords || size+len(s) > chunkWords {
				size -= len(now[0])
				now = now[1:]
			}
		}
		now = append(now, s)
		size += len(s)
	}
	flush()
	return out
}

func newPiece(sentences [][]string) piece {
	var p piece
	var all []string
	for _, s := range sentences {
		all = append(all, s...)
		p.passages = append(p.passages, passages(s)...)
	}
	p.text = strings.Join(all, " ")
	return p
}

// passages returns a sentence as it is, or cut between words into parts of at most
// passageRunes characters. The parts are about as long as each other, so that none is
// a word or two that says nothing. Only a word that is too long itself is cut inside.
func passages(sentence []string) []string {
	rest := []rune(strings.Join(sentence, " "))
	var out []string
	for len(rest) > passageRunes {
		parts := (len(rest) + passageRunes - 1) / passageRunes
		goal := (len(rest) + parts - 1) / parts
		// The first space from the goal on, or else the last one before it.
		cut := goal
		for cut <= passageRunes && rest[cut] != ' ' {
			cut++
		}
		if cut > passageRunes {
			for cut = goal; cut > 0 && rest[cut] != ' '; cut-- {
			}
		}
		if cut > 0 {
			out = append(out, string(rest[:cut]))
			rest = rest[cut+1:]
			continue
		}
		// Not between a letter and its sign, if that can be helped.
		for cut = passageRunes; cut > 1 && unicode.IsMark(rest[cut]); cut-- {
		}
		if cut == 1 {
			cut = passageRunes
		}
		out = append(out, string(rest[:cut]))
		rest = rest[cut:]
	}
	return append(out, string(rest))
}

// chunk is one row of search_chunk. unit is -1 for the one that stands for the
// whole lesson. It has no passages: its text is short enough to show.
type chunk struct {
	unit    int
	no      int
	kind    string
	anchor  string
	context string
	piece
}

// input is what the model reads.
func (c chunk) input() string {
	if c.context == "" {
		return c.text
	}
	return c.context + "\n" + c.text
}

// chunks returns the rows of one lesson. The first holds the title, because the
// two searches look only at the text of chunks. Its anchor is empty: it is the
// whole lesson, not a place in it.
//
// A title is too short alone, so the model reads it with its course. The text of a
// lesson is read alone: with course and title in front, the sample questions found
// the right lesson less often.
func chunks(course string, it Item) []chunk {
	out := []chunk{{unit: -1, kind: "summary", anchor: "{}", context: course, piece: piece{text: it.Title}}}
	for u, unit := range it.Units {
		for n, p := range split(unit.Text) {
			out = append(out, chunk{unit: u, no: n, kind: "chunk", anchor: string(unit.Anchor), piece: p})
		}
	}
	return out
}
