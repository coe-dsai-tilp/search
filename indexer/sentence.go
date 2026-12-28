package main

import (
	"slices"
	"strings"
	"unicode"
)

// abbreviations end with a full stop that does not end the sentence. Letters with
// stops between them, such as e.g., i.e. and U.S., need no entry.
var abbreviations = []string{"etc", "vs", "cf", "al", "approx", "fig", "figs", "eq", "eqs",
	"dr", "mr", "mrs", "ms", "prof", "st", "ph.d", "डॉ"}

// sentences cuts a text into sentences, each as its words. A sentence ends at . ? !
// or a danda with white space after it, and at a blank line. No word is left out.
func sentences(text string) [][]string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	var out [][]string
	var now []string
	end := func() {
		if len(now) == 0 {
			return
		}
		// Marks alone are no sentence, such as the last two of ". . .".
		if n := len(out); n > 0 && !slices.ContainsFunc(now, hasLetter) {
			out[n-1] = append(out[n-1], now...)
		} else {
			out = append(out, now)
		}
		now = nil
	}
	for line := range strings.SplitSeq(text, "\n") {
		words := strings.Fields(line)
		if len(words) == 0 {
			end()
		}
		for _, w := range words {
			now = append(now, w)
			if endsSentence(w, len(now) == 1) {
				end()
			}
		}
	}
	end()
	return out
}

func hasLetter(word string) bool {
	return strings.ContainsFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

// endsSentence says whether a sentence ends after this word. When in doubt about a
// full stop it says no: a sentence too long is better than half a one.
func endsSentence(word string, first bool) bool {
	word = strings.TrimRight(word, `"'”’»)]}`)
	if strings.HasSuffix(word, "?") || strings.HasSuffix(word, "!") ||
		strings.HasSuffix(word, "।") || strings.HasSuffix(word, "॥") {
		return true
	}
	word, ok := strings.CutSuffix(word, ".")
	if !ok {
		return false
	}
	word = strings.TrimLeft(word, `"'“‘«([{`)
	if slices.Contains(abbreviations, strings.ToLower(word)) {
		return false
	}
	letters := []rune(word)
	if len(letters) == 1 && unicode.IsUpper(letters[0]) { // an initial: C. V. Raman
		return false
	}
	if first && (len(letters) == 1 && unicode.IsLetter(letters[0]) || isNumber(word)) { // a list: 1. or a.
		return false
	}
	return !isLettersWithStops(word)
}

func isNumber(word string) bool {
	return word != "" && !strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsDigit(r) })
}

// isLettersWithStops is true for e.g, i.e and U.S, without their last stop.
func isLettersWithStops(word string) bool {
	parts := strings.Split(word, ".")
	return len(parts) > 1 && !slices.ContainsFunc(parts, func(p string) bool {
		r := []rune(p)
		return len(r) != 1 || !unicode.IsLetter(r[0])
	})
}
