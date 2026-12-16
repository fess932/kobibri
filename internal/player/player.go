package player

import (
	"embed"
	"math"
)

//go:embed player.js player.css
var Assets embed.FS

type Cue struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
	Para  int     `json:"para"`
	Head  bool    `json:"head,omitempty"`
}

type Track struct {
	Duration float64   `json:"duration"`
	Peaks    []float64 `json:"peaks"`
	Cues     []Cue     `json:"cues"`
}

func Peaks(samples []int16, n int) []float64 {
	n = min(n, len(samples))
	if n <= 0 {
		return nil
	}
	out := make([]float64, n)
	top := 0.0
	for i := range out {
		part := samples[i*len(samples)/n : (i+1)*len(samples)/n]
		sum := 0.0
		for _, s := range part {
			sum += float64(s) * float64(s)
		}
		out[i] = math.Sqrt(sum / float64(len(part)))
		top = max(top, out[i])
	}
	for i := range out {
		if top > 0 {
			out[i] = math.Round(out[i]/top*1000) / 1000
		}
	}
	return out
}
