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
	"unicode/utf8"
)

// cue is one caption of a video, with its time in seconds.
type cue struct {
	start, end float64
	text       string
}

// cueSeconds is how long a stretch of video one unit covers, about. A match opens the
// video at the start of its stretch, so it must be short, and still hold a thought.
const cueSeconds = 45

// rollUp is how many lines captions that roll up show at once, at most.
const rollUp = 10

var (
	timing = regexp.MustCompile(`^\s*((?:\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)\s*-->\s*((?:\d{1,2}:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)(?:\s|$)`)
	// A line that is meant to be a time. It must not be lost without a word.
	badTiming = regexp.MustCompile(`^\s*-?\d+:[\d:.,;\s-]*(?:-->|->|[–—]>)`)
	asides    = regexp.MustCompile(`^(?:NOTE|STYLE|REGION)(?:\s|$)`)
	number    = regexp.MustCompile(`^\s*\d+\s*$`)
	// Only the tags that captions have, so that "a < b and c > d" stays.
	tag = regexp.MustCompile(`(?i)</?(?:c|b|i|u|ruby|rt)(?:\.[^<>\s]*)?>|</?(?:v|lang|font)(?:[.\s][^<>]*)?>|<[\d:.]+>|\{\\[^{}]*\}`)
	// A sign written as in HTML. Without the semicolon it is ordinary text.
	entity = regexp.MustCompile(`&(?:#\d+|#[xX][0-9a-fA-F]+|[a-zA-Z]+);`)
)

// readCues reads captions in WebVTT or SubRip (.srt). A cue is a line with its times,
// and all text up to the next one, also after an empty line, as ffmpeg reads it. Left
// out are the number or name of a cue, and the header, notes and styles of WebVTT.
func readCues(text string) ([]cue, error) {
	text = strings.TrimPrefix(text, "\uFEFF")
	if !utf8.ValidString(text) || strings.Contains(text, "\x00") {
		return nil, errors.New("it is not UTF-8 text. Save it as UTF-8")
	}
	vtt := strings.HasPrefix(text, "WEBVTT")
	all := strings.Split(clean(strings.ReplaceAll(text, "\r\r\n", "\n")), "\n")
	blank := func(i int) bool { return i < 0 || strings.TrimSpace(all[i]) == "" }
	var out []cue
	var lines, before []string // of the cue that is read, and of the one before it
	end := func() {
		if len(out) == 0 {
			return
		}
		c := &out[len(out)-1]
		// Captions that roll up begin with the last lines of the ones before.
		same := 0
		if len(out) > 1 {
			if last := out[len(out)-2]; c.start >= last.start && c.start-last.end < 1 {
				for n := min(len(lines), len(before), rollUp); n > 0 && same == 0; n-- {
					if slices.Equal(lines[:n], before[len(before)-n:]) {
						same = n
					}
				}
			}
		}
		c.text = strings.Join(lines[same:], " ")
		before, lines = lines, nil
	}
	aside := false // in a note or a style
	for i, line := range all {
		if m := timing.FindStringSubmatch(line); m != nil {
			end()
			c := cue{start: seconds(m[1]), end: seconds(m[2])}
			if c.end < c.start {
				return nil, fmt.Errorf("a caption ends before it starts: %s", strings.TrimSpace(line))
			}
			out = append(out, c)
			aside = false
			continue
		}
		if badTiming.MatchString(line) {
			return nil, fmt.Errorf("cannot read the time of a caption: %s", strings.TrimSpace(line))
		}
		if blank(i) {
			aside = false
			continue
		}
		if vtt && blank(i-1) && asides.MatchString(line) {
			aside = true
		}
		// The number or name of the next cue. Without an empty line before it, only a
		// number is one.
		name := i+1 < len(all) && timing.MatchString(all[i+1]) && (blank(i-1) || number.MatchString(line))
		if aside || name || len(out) == 0 {
			continue
		}
		if line = strings.Join(strings.Fields(entity.ReplaceAllStringFunc(tag.ReplaceAllString(line, ""), html.UnescapeString)), " "); line != "" {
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
