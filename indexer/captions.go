package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// cue is one caption of a video, with its time in seconds.
type cue struct {
	start, end float64
	text       string
}

// cueSeconds is how long a stretch of video one unit covers, about. A match opens the
// video at the start of its stretch, so it must be short, and still hold a thought.
const cueSeconds = 45

var (
	timing = regexp.MustCompile(`^\s*((?:\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)\s*-->\s*((?:\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)(?:\s|$)`)
	// A line that is meant to be a time. It must not be lost without a word.
	badTiming = regexp.MustCompile(`^\s*\d[\d:.,;\s]*-->`)
	number    = regexp.MustCompile(`^\s*\d+\s*$`)
	// Only the tags that captions have, so that "a < b and c > d" stays.
	tag = regexp.MustCompile(`(?i)</?(?:c|b|i|u|ruby|rt)(?:\.[^<>\s]*)?>|</?(?:v|lang|font)(?:[.\s][^<>]*)?>|<[\d:.]+>`)
)

// readCues reads captions in WebVTT or SubRip (.srt). The two differ only in what is
// around the cues: a cue is a line with its times, and the lines after it up to an
// empty one. Everything else is left out: headers, notes, styles and cue numbers.
func readCues(text string) ([]cue, error) {
	if strings.Contains(text, "\x00") {
		return nil, errors.New("it is not UTF-8 text. Save it as UTF-8")
	}
	var out []cue
	var lines, before []string // of the cue that is read, and of the one before it
	in := false
	end := func() {
		if len(out) == 0 {
			return
		}
		c := &out[len(out)-1]
		// Captions that roll up begin with the last lines of the ones before.
		same := 0
		if len(out) > 1 && c.start-out[len(out)-2].end < 1 {
			for n := min(len(lines), len(before)); n > 0 && same == 0; n-- {
				if slices.Equal(lines[:n], before[len(before)-n:]) {
					same = n
				}
			}
		}
		c.text = strings.Join(lines[same:], " ")
		before, lines = lines, nil
	}
	for line := range strings.SplitSeq(clean(strings.TrimPrefix(text, "\uFEFF")), "\n") {
		if m := timing.FindStringSubmatch(line); m != nil {
			// Without an empty line in between, the number of this cue looks like text.
			if n := len(lines); in && n > 0 && number.MatchString(lines[n-1]) {
				lines = lines[:n-1]
			}
			end()
			c := cue{start: seconds(m[1]), end: seconds(m[2])}
			if c.end < c.start {
				return nil, fmt.Errorf("a caption ends before it starts: %s", strings.TrimSpace(line))
			}
			out = append(out, c)
			in = true
			continue
		}
		if badTiming.MatchString(line) {
			return nil, fmt.Errorf("cannot read the time of a caption: %s", strings.TrimSpace(line))
		}
		// YouTube has lines with one space inside a cue.
		if line == "" {
			in = false
		}
		line = strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(line, ""))), " ")
		if in && line != "" {
			lines = append(lines, line)
		}
	}
	end()
	if len(out) == 0 {
		return nil, errors.New("there are no captions in it")
	}
	slices.SortStableFunc(out, func(a, b cue) int { return cmp.Compare(a.start, b.start) })
	return out, nil
}

func seconds(s string) float64 {
	total := 0.0
	for p := range strings.SplitSeq(strings.Replace(s, ",", ".", 1), ":") {
		n, _ := strconv.ParseFloat(p, 64) // the pattern lets only numbers through
		total = total*60 + n
	}
	return total
}

// cueUnits puts the captions into stretches of about cueSeconds, and never cuts one.
func cueUnits(cues []cue) []Unit {
	var units []Unit
	var texts []string
	var start, end float64
	flush := func() {
		if text := strings.Join(texts, "\n"); hasLetter(text) {
			anchor, _ := json.Marshal(map[string]int{"t_start": int(start), "t_end": int(math.Ceil(end))})
			units = append(units, Unit{Modality: "video", Anchor: anchor, Text: text, source: "captions"})
		}
		texts = nil
	}
	for _, c := range cues {
		if c.text == "" {
			continue
		}
		if len(texts) > 0 && c.end-start > cueSeconds {
			flush()
		}
		if len(texts) == 0 {
			start, end = c.start, c.end
		}
		texts = append(texts, c.text)
		end = max(end, c.end)
	}
	flush()
	return units
}
