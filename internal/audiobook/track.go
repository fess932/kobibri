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
	pauseChars    = 6.0
	pauseBonus    = 0.3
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
	spans := partSpans(groups, parts, total)
	var texts []player.Cue
	for k := range groups {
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
		if len(spans) == len(groups) {
			cues = append(cues, spread(texts, spans[k], quiet)...)
			texts = nil
		}
	}
	if len(texts) > 0 {
		cues = spread(texts, spans[0], quiet)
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

func partSpans(groups [][]Segment, parts []time.Duration, total float64) []span {
	if len(parts) != len(groups) {
		return []span{{0, total}}
	}
	out := make([]span, len(groups))
	at := 0.0
	for k, d := range parts {
		out[k] = span{at, min(at+d.Seconds(), total)}
		at += d.Seconds() + partPause.Seconds()
	}
	return out
}

func weight(text string) float64 {
	return float64(len([]rune(text))) + pauseChars*float64(strings.Count(text, ",")+strings.Count(text, ";")+strings.Count(text, ":")+strings.Count(text, "—"))
}

func spread(cues []player.Cue, sp span, quiet []span) []player.Cue {
	weights := make([]float64, len(cues))
	for i, c := range cues {
		weights[i] = weight(c.Text)
	}
	for i, s := range align(weights, sp, quiet) {
		cues[i].Start, cues[i].End = round(s.from), round(s.to)
	}
	return cues
}

func align(weights []float64, sp span, quiet []span) []span {
	n := len(weights)
	var cand []span
	for _, q := range quiet {
		if q.from > sp.from && q.to < sp.to {
			cand = append(cand, q)
		}
	}
	if n <= 1 || len(cand) < n-1 {
		return cut(weights, sp)
	}
	sum := 0.0
	for _, w := range weights {
		sum += w
	}
	rate := (sp.to - sp.from) * 0.9 / sum
	var best []span
	for range 2 {
		got := choose(weights, sp, cand, rate)
		if got == nil {
			break
		}
		best = got
		speech := 0.0
		for _, s := range got {
			speech += s.to - s.from
		}
		rate = speech / sum
	}
	if best == nil {
		return cut(weights, sp)
	}
	return best
}

func choose(weights []float64, sp span, cand []span, rate float64) []span {
	n, m := len(weights), len(cand)
	inf := math.Inf(1)
	cost := func(k int, from, to float64) float64 {
		want := weights[k] * rate
		got := to - from
		if got < want*0.3 || got > want*3 {
			return inf
		}
		r := math.Log(got / want)
		return r * r * min(1, weights[k]/40)
	}
	bonus := func(q span) float64 { return pauseBonus * min(q.to-q.from, 0.8) }
	prev := make([]float64, m)
	from := make([][]int32, n-1)
	for j := range cand {
		prev[j] = cost(0, sp.from, cand[j].from) - bonus(cand[j])
	}
	from[0] = make([]int32, m)
	for k := 1; k < n-1; k++ {
		cur := make([]float64, m)
		from[k] = make([]int32, m)
		for j := range cand {
			cur[j] = inf
			for i := j - 1; i >= 0; i-- {
				if prev[i] == inf {
					continue
				}
				got := cand[j].from - cand[i].to
				if got > weights[k]*rate*3 {
					break
				}
				if c := prev[i] + cost(k, cand[i].to, cand[j].from); c < cur[j] {
					cur[j], from[k][j] = c, int32(i)
				}
			}
			if cur[j] < inf {
				cur[j] -= bonus(cand[j])
			}
		}
		prev = cur
	}
	end, at := inf, -1
	for j := range cand {
		if prev[j] == inf {
			continue
		}
		if c := prev[j] + cost(n-1, cand[j].to, sp.to); c < end {
			end, at = c, j
		}
	}
	if at < 0 {
		return nil
	}
	picks := make([]int, n-1)
	for k := n - 2; k >= 0; k-- {
		picks[k] = at
		at = int(from[k][at])
	}
	out := make([]span, n)
	start := sp.from
	for k, j := range picks {
		out[k] = span{start, cand[j].from}
		start = cand[j].to
	}
	out[n-1] = span{start, sp.to}
	return out
}

func cut(weights []float64, sp span) []span {
	out := make([]span, len(weights))
	sum := 0.0
	for _, w := range weights {
		sum += w
	}
	at, acc := sp.from, 0.0
	for i, w := range weights {
		acc += w
		end := sp.from + (sp.to-sp.from)*acc/sum
		out[i] = span{at, end}
		at = end
	}
	return out
}

func round(f float64) float64 { return math.Round(f*100) / 100 }
