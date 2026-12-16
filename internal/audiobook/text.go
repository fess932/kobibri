package audiobook

import (
	"regexp"
	"strings"
	"unicode"
)

type Segment struct {
	Tag  int    `json:"tag"`
	Text string `json:"text"`
	Para int    `json:"p,omitempty"`
}

type piece struct {
	text  string
	join  string
	kind  string
	sound bool
}

var (
	soundRe   = regexp.MustCompile(`^\*([^*]+)\*$`)
	bracketRe = regexp.MustCompile(`<[^<>]*>|«[^«»]*»`)
	dashRe    = regexp.MustCompile(`(?:^|\s)[—–]\s+`)
	wordRe    = regexp.MustCompile(`[\p{L}-]+`)
	sentRe    = regexp.MustCompile(`[^.!?…]+[.!?…]+`)
	capsGapRe = regexp.MustCompile(`^[\s,!?.…:;—-]+$`)
	endRe     = regexp.MustCompile(`[.!?…]\s*$`)
	innerRe   = regexp.MustCompile(`([.!?…]\s+)(\p{Ll})`)
)

func hasLetterOrDigit(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

func pieces(paragraph string) []piece {
	t := strings.TrimSpace(paragraph)
	if strings.IndexFunc(t, unicode.IsLetter) < 0 {
		return nil
	}
	if m := soundRe.FindStringSubmatch(t); m != nil {
		word := []rune(strings.ToLower(strings.TrimRight(strings.TrimSpace(m[1]), "!")))
		word[0] = unicode.ToUpper(word[0])
		return []piece{{text: string(word) + "!", join: " ", kind: "plain", sound: true}}
	}
	var out []piece
	add := func(text, join, kind string) {
		text = strings.TrimSpace(strings.NewReplacer("*", "", "<", "", ">", "").Replace(text))
		text = strings.TrimSpace(strings.TrimLeft(text, "—–- "))
		if hasLetterOrDigit(text) {
			out = append(out, piece{text: fixCaps(text), join: join, kind: kind})
		}
	}
	plain := func(part string) {
		subs := dashRe.Split(part, -1)
		for i, sub := range subs {
			if i == 0 {
				add(sub, " ", "plain")
			} else {
				add(sub, " — ", "dash")
			}
		}
	}
	at := 0
	for _, loc := range bracketRe.FindAllStringIndex(t, -1) {
		plain(t[at:loc[0]])
		inner := t[loc[0]:loc[1]]
		kind := "quote"
		if strings.HasPrefix(inner, "<") {
			kind = "system"
		}
		_, open := utf8First(inner)
		_, close := utf8Last(inner)
		add(inner[open:len(inner)-close], " ", kind)
		at = loc[1]
	}
	plain(t[at:])
	return out
}

func utf8First(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

func utf8Last(s string) (rune, int) {
	rs := []rune(s)
	if len(rs) == 0 {
		return 0, 0
	}
	return rs[len(rs)-1], len(string(rs[len(rs)-1]))
}

func allUpper(word string) bool {
	letters := 0
	for _, r := range word {
		if unicode.IsLetter(r) {
			letters++
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return letters > 0
}

func letterCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

func fixCaps(text string) string {
	words := wordRe.FindAllStringIndex(text, -1)
	var b strings.Builder
	at := 0
	for i := 0; i < len(words); {
		j := i
		for j < len(words) && allUpper(text[words[j][0]:words[j][1]]) &&
			(j == i || capsGapRe.MatchString(text[words[j-1][1]:words[j][0]])) {
			j++
		}
		if j-i < 2 || letterCount(text[words[i][0]:words[j-1][1]]) < 6 {
			i = max(j, i+1)
			continue
		}
		start, end := words[i][0], words[j-1][1]
		low := innerRe.ReplaceAllStringFunc(strings.ToLower(text[start:end]), func(m string) string {
			sub := innerRe.FindStringSubmatch(m)
			return sub[1] + strings.ToUpper(sub[2])
		})
		before := text[:start]
		if !hasLetterOrDigit(before) || endRe.MatchString(before) {
			rs := []rune(low)
			rs[0] = unicode.ToUpper(rs[0])
			low = string(rs)
		}
		b.WriteString(text[at:start])
		b.WriteString(low)
		at = end
		i = j
	}
	b.WriteString(text[at:])
	return b.String()
}

func speechMarks(paragraph string, pcs []piece) []bool {
	t := strings.TrimSpace(paragraph)
	speech := strings.HasPrefix(t, "—") || strings.HasPrefix(t, "–")
	out := make([]bool, 0, len(pcs))
	prev := ""
	for _, pc := range pcs {
		var said bool
		switch {
		case pc.kind == "system":
			said = true
		case pc.kind == "quote":
			said = prev == "" || endsWithAny(strings.TrimSpace(prev), ":.!?…")
		case pc.kind == "dash" && len(out) > 0:
			if speech && endsWithAny(prev, ",!?…") {
				speech = false
			} else if !speech && endsWithAny(prev, ".:") {
				speech = true
			}
			said = speech
		default:
			said = speech
		}
		out = append(out, said)
		prev = pc.text
	}
	return out
}

func endsWithAny(s, chars string) bool {
	r, _ := utf8Last(s)
	return r != 0 && strings.ContainsRune(chars, r)
}

func Mark(title string, paragraphs []string) []Segment {
	var segs []Segment
	turn, lastSaid := 0, -2
	all := append([]string{title}, paragraphs...)
	for i, p := range all {
		pcs := pieces(p)
		marks := make([]bool, len(pcs))
		if i > 0 {
			marks = speechMarks(p, pcs)
		}
		if anyTrue(marks) {
			if lastSaid == i-1 {
				turn++
			} else {
				turn = 0
			}
			lastSaid = i
		}
		start := len(segs)
		for k, pc := range pcs {
			tag := 0
			if marks[k] && !pc.sound {
				tag = 1 + turn%2
			}
			if len(segs) > start && segs[len(segs)-1].Tag == tag {
				segs[len(segs)-1].Text += pc.join + pc.text
				continue
			}
			segs = append(segs, Segment{Tag: tag, Text: pc.text, Para: i})
		}
	}
	return segs
}

func anyTrue(bs []bool) bool {
	for _, b := range bs {
		if b {
			return true
		}
	}
	return false
}

const sampleSentences = 3

func Sample(description string) string {
	var sents []string
	for _, s := range sentRe.FindAllString(strings.Join(strings.Fields(description), " "), -1) {
		if s = strings.TrimSpace(s); letterCount(s) > 0 {
			sents = append(sents, clip(s, 85))
		}
		if len(sents) == sampleSentences {
			break
		}
	}
	stock := []string{"Это история, которую стоит услышать.", "Всё началось внезапно.",
		"Никто не знал, чем это кончится."}
	for len(sents) < sampleSentences {
		sents = append(sents, stock[len(sents)])
	}
	var b strings.Builder
	for i, s := range sents {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("<|speaker:")
		b.WriteByte(byte('0' + i))
		b.WriteString("|>")
		b.WriteString(s)
	}
	return b.String()
}

func clip(sentence string, limit int) string {
	rs := []rune(sentence)
	if len(rs) <= limit {
		return sentence
	}
	cut := string(rs[:limit])
	if i := strings.LastIndex(cut, ","); i > len(cut)/3 {
		cut = cut[:i]
	} else if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:—-") + "."
}
