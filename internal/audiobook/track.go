package audiobook

import (
	"encoding/binary"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/fess932/kobibri/internal/player"
)

const (
	peakCount     = 1200
	quietLevel    = 400
	quietWindow   = 0.01
	sentencePause = 0.12
	partGap       = 0.35
	partReach     = 15.0
	sentenceReach = 2.0
)

var cueRe = regexp.MustCompile(`[^.!?…]+(?:[.!?…]+["»”)]*|$)`)

type span struct{ from, to float64 }

func BuildTrack(wav []byte, segs []Segment, parts []time.Duration) (player.Track, error) {
	w, err := parseWAV(wav)
	if err != nil {
		return player.Track{}, err
	}
	samples, err := firstChannel(w)
	if err != nil {
		return player.Track{}, err
	}
	rate := float64(w.rate)
	total := float64(len(samples)) / rate
	quiet := pauses(samples, rate)
	groups := split(segs)
	paras := false
	for _, s := range segs {
		paras = paras || s.Para > 0
	}
	var cues []player.Cue
	n := 0
	for k, sp := range partSpans(groups, parts, total, quiet) {
		var texts []player.Cue
		for _, s := range groups[k] {
			para, head := s.Para, s.Para == 0
			if !paras {
				para, head = n, n == 0
			}
			n++
			for _, sent := range cueRe.FindAllString(s.Text, -1) {
				if sent = strings.TrimSpace(sent); sent != "" {
					texts = append(texts, player.Cue{Text: sent, Para: para, Head: head})
				}
			}
		}
		cues = append(cues, spread(texts, sp, quiet)...)
	}
	return player.Track{Duration: round(total), Peaks: player.Peaks(samples, peakCount), Cues: cues}, nil
}

func firstChannel(w wavInfo) ([]int16, error) {
	if len(w.format) < 16 || binary.LittleEndian.Uint16(w.format[14:]) != 16 {
		return nil, errors.New("only 16-bit audio has a track")
	}
	step := int(w.block)
	out := make([]int16, len(w.data)/step)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(w.data[i*step:]))
	}
	return out, nil
}

func pauses(samples []int16, rate float64) []span {
	win := max(1, int(rate*quietWindow))
	var out []span
	start := -1
	for i := 0; i <= len(samples); i += win {
		loud := i == len(samples)
		for _, s := range samples[min(i, len(samples)):min(i+win, len(samples))] {
			if s > quietLevel || s < -quietLevel {
				loud = true
				break
			}
		}
		switch {
		case !loud && start < 0:
			start = i
		case loud && start >= 0:
			if sp := (span{float64(start) / rate, float64(min(i, len(samples))) / rate}); sp.to-sp.from >= sentencePause {
				out = append(out, sp)
			}
			start = -1
		}
	}
	return out
}

func partSpans(groups [][]Segment, parts []time.Duration, total float64, quiet []span) []span {
	out := make([]span, len(groups))
	if len(parts) == len(groups) {
		at := 0.0
		for k, d := range parts {
			out[k] = span{at, min(at+d.Seconds(), total)}
			at += d.Seconds() + partPause.Seconds()
		}
		return out
	}
	weights := make([]float64, len(groups))
	for k, g := range groups {
		for _, s := range g {
			weights[k] += float64(len([]rune(s.Text)))
		}
	}
	var long []span
	for _, q := range quiet {
		if q.to-q.from >= partGap {
			long = append(long, q)
		}
	}
	return cut(weights, span{0, total}, long, partReach)
}

func spread(cues []player.Cue, sp span, quiet []span) []player.Cue {
	weights := make([]float64, len(cues))
	for i, c := range cues {
		weights[i] = float64(len([]rune(c.Text)))
	}
	for i, s := range cut(weights, sp, quiet, sentenceReach) {
		cues[i].Start, cues[i].End = round(s.from), round(s.to)
	}
	return cues
}

func cut(weights []float64, sp span, quiet []span, reach float64) []span {
	out := make([]span, len(weights))
	sum := 0.0
	for _, w := range weights {
		sum += w
	}
	at, acc := sp.from, 0.0
	for i, w := range weights {
		acc += w
		if i == len(weights)-1 {
			out[i] = span{at, sp.to}
			break
		}
		guess := sp.from + (sp.to-sp.from)*acc/sum
		end, next := guess, guess
		best := reach
		for _, q := range quiet {
			mid := (q.from + q.to) / 2
			if d := math.Abs(mid - guess); d < best && q.from > at && q.to < sp.to {
				best, end, next = d, q.from, q.to
			}
		}
		out[i] = span{at, end}
		at = next
	}
	return out
}

func round(f float64) float64 { return math.Round(f*100) / 100 }
