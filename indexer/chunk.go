package main

import "strings"

const (
	chunkWords   = 180 // well below what the model can read _(assumed)_
	overlapWords = 30
)

// split cuts a text into pieces of at most chunkWords words. Each piece repeats
// the last words of the one before, so a sentence on the border is whole in one.
func split(text string) []string {
	words := strings.Fields(text)
	var out []string
	for start := 0; start < len(words); start += chunkWords - overlapWords {
		end := min(start+chunkWords, len(words))
		out = append(out, strings.Join(words[start:end], " "))
		if end == len(words) {
			break
		}
	}
	return out
}

// chunk is one row of search_chunk. unit is -1 for the one that stands for the
// whole lesson.
type chunk struct {
	unit    int
	no      int
	kind    string
	anchor  string
	context string
	text    string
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
	out := []chunk{{unit: -1, kind: "summary", anchor: "{}", context: course, text: it.Title}}
	for u, unit := range it.Units {
		for n, text := range split(unit.Text) {
			out = append(out, chunk{unit: u, no: n, kind: "chunk", anchor: string(unit.Anchor), text: text})
		}
	}
	return out
}
