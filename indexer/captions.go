package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"regexp"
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
	timing = regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{2}[.,]\d{3})\s+-->\s+((?:\d+:)?\d{1,2}:\d{2}[.,]\d{3})(?:\s|$)`)
	tag    = regexp.MustCompile(`</?[a-zA-Z0-9][^<>]*>`)
)

// readCues reads captions in WebVTT or SubRip (.srt). The two differ only in what is
// around the cues: a cue is a line with its times, and the lines after it up to a
// blank one. Everything else is left out: headers, notes, styles and cue numbers.
func readCues(text string) ([]cue, error) {
	var out []cue
	var last string // the line before, to drop the repeats of captions that roll up
	in := false
	for line := range strings.SplitSeq(clean(strings.TrimPrefix(text, "\uFEFF")), "\n") {
		if m := timing.FindStringSubmatch(line); m != nil {
			c := cue{start: seconds(m[1]), end: seconds(m[2])}
			if c.end < c.start {
				return nil, fmt.Errorf("a caption ends before it starts: %s", strings.TrimSpace(line))
			}
			out = append(out, c)
			in = true
			continue
		}
		line = strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(line, ""))), " ")
		if line == "" {
			in = false
			continue
		}
		if !in || line == last {
			continue
		}
		last = line
		c := &out[len(out)-1]
		c.text = strings.TrimSpace(c.text + " " + line)
	}
	if len(out) == 0 {
		return nil, errors.New("there are no captions in it")
	}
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
