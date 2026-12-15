package audiobook

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/fess932/ntranslate/llm"
)

type Model interface {
	JSON(ctx context.Context, system, user string, schema map[string]any, out any) (llm.Usage, error)
}

const numbersPrompt = `Write every number and unit in these Russian texts in words, in the right case and gender ("60 см" -> "шестьдесят сантиметров"). Change nothing else. Answer JSON {"t": {"<id>": "<text>"}}.`

var numbersSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"t": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
	},
	"required": []string{"t"},
}

var (
	digitRe    = regexp.MustCompile(`\d`)
	digitRunRe = regexp.MustCompile(`\d+|&`)
	ruWordRe   = regexp.MustCompile(`[\p{L}\d&]+`)
)

func SpellNumbers(ctx context.Context, m Model, segs []Segment) ([]Segment, error) {
	var lines []string
	for i, s := range segs {
		if digitRe.MatchString(s.Text) {
			lines = append(lines, fmt.Sprintf("[%d] %s", i, s.Text))
		}
	}
	if len(lines) == 0 {
		return segs, nil
	}
	var ans struct {
		T map[string]string `json:"t"`
	}
	if _, err := m.JSON(ctx, numbersPrompt, strings.Join(lines, "\n"), numbersSchema, &ans); err != nil {
		return segs, err
	}
	out := append([]Segment(nil), segs...)
	for id, text := range ans.T {
		i, err := strconv.Atoi(strings.Trim(id, "[] "))
		if err != nil || i < 0 || i >= len(out) || !digitRe.MatchString(out[i].Text) {
			continue
		}
		if !digitRe.MatchString(text) && faithful(out[i].Text, text) {
			out[i].Text = text
		}
	}
	return out, nil
}

func words(s string) []string {
	var out []string
	for _, w := range ruWordRe.FindAllString(strings.ToLower(s), -1) {
		if !digitRunRe.MatchString(w) {
			out = append(out, w)
		}
	}
	return out
}

func faithful(src, got string) bool {
	a, b := words(src), words(got)
	kept := lcs(a, b)
	budget := 6*len(digitRunRe.FindAllString(src, -1)) + 2
	return float64(kept) >= 0.92*float64(len(a)) && len(b)-kept <= budget
}

func lcs(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			switch {
			case a[i-1] == b[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] >= cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
