package audiobook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrNoVoice   = errors.New("audiobook: no such voice")
	ErrVoiceUsed = errors.New("audiobook: the voice is used by a book")
	ErrTooLong   = errors.New("audiobook: a voice sample must be 30 seconds or shorter")
	idRe         = regexp.MustCompile(`^[a-z0-9]+$`)
	tagRe        = regexp.MustCompile(`<\|speaker:(\d+)\|>`)
)

type Library struct {
	Root string
}

type Voice struct {
	ID       string
	Name     string
	Text     string
	Duration time.Duration
	Books    []string
}

func (l *Library) voices() string            { return filepath.Join(l.Root, "voices") }
func (l *Library) books() string             { return filepath.Join(l.Root, "books") }
func (l *Library) voiceDir(id string) string { return filepath.Join(l.voices(), id) }
func (l *Library) BookDir(bookID string) string {
	return filepath.Join(l.books(), filepath.Base(bookID))
}

func (l *Library) VoiceWAV(id string) (string, error) {
	if !idRe.MatchString(id) {
		return "", ErrNoVoice
	}
	p := filepath.Join(l.voiceDir(id), "voice.wav")
	if _, err := os.Stat(p); err != nil {
		return "", ErrNoVoice
	}
	return p, nil
}

func (l *Library) Voices() ([]Voice, error) {
	entries, err := os.ReadDir(l.voices())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	users := l.users()
	var out []Voice
	for _, e := range entries {
		if !e.IsDir() || !idRe.MatchString(e.Name()) {
			continue
		}
		v, err := l.Voice(e.Name())
		if err != nil {
			continue
		}
		v.Books = users[v.ID]
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Voice) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (l *Library) Voice(id string) (Voice, error) {
	wav, err := l.VoiceWAV(id)
	if err != nil {
		return Voice{}, err
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		return Voice{}, err
	}
	d, err := Duration(data)
	if err != nil {
		return Voice{}, err
	}
	text, _ := os.ReadFile(filepath.Join(l.voiceDir(id), "text.txt"))
	name, _ := os.ReadFile(filepath.Join(l.voiceDir(id), "name.txt"))
	return Voice{ID: id, Name: strings.TrimSpace(string(name)), Text: strings.TrimSpace(string(text)), Duration: d}, nil
}

func (l *Library) Reference(id string) ([]byte, string, error) {
	wav, err := l.VoiceWAV(id)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		return nil, "", err
	}
	text, err := os.ReadFile(filepath.Join(l.voiceDir(id), "text.txt"))
	return data, strings.TrimSpace(string(text)), err
}

func (l *Library) Add(name string, wav []byte, text string) (string, error) {
	d, err := Duration(wav)
	if err != nil {
		return "", err
	}
	if d > MaxReference {
		return "", ErrTooLong
	}
	if !tagRe.MatchString(text) {
		text = Tagged(text)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := strconv.FormatInt(time.Now().Unix(), 36) + hex.EncodeToString(b)
	dir := l.voiceDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for file, body := range map[string][]byte{"voice.wav": wav, "text.txt": []byte(text), "name.txt": []byte(strings.TrimSpace(name))} {
		if err := os.WriteFile(filepath.Join(dir, file), body, 0o644); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (l *Library) Rename(id, name string) error {
	if _, err := l.VoiceWAV(id); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(l.voiceDir(id), "name.txt"), []byte(strings.TrimSpace(name)), 0o644)
}

func (l *Library) Delete(id string) error {
	if _, err := l.VoiceWAV(id); err != nil {
		return err
	}
	if len(l.users()[id]) > 0 {
		return ErrVoiceUsed
	}
	return os.RemoveAll(l.voiceDir(id))
}

func (l *Library) BookVoice(bookID string) string {
	b, err := os.ReadFile(filepath.Join(l.BookDir(bookID), "voice"))
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if _, err := l.VoiceWAV(id); err != nil {
		return ""
	}
	return id
}

func (l *Library) SetBookVoice(bookID, id string) error {
	if _, err := l.VoiceWAV(id); err != nil {
		return err
	}
	if err := os.MkdirAll(l.BookDir(bookID), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(l.BookDir(bookID), "voice"), []byte(id), 0o644)
}

func (l *Library) users() map[string][]string {
	out := map[string][]string{}
	entries, _ := os.ReadDir(l.books())
	for _, e := range entries {
		if id := l.BookVoice(e.Name()); id != "" {
			out[id] = append(out[id], e.Name())
		}
	}
	return out
}

func (l *Library) candidates(bookID string) string {
	return filepath.Join(l.BookDir(bookID), "candidates")
}

func (l *Library) Candidates(bookID string) []int {
	entries, _ := os.ReadDir(l.candidates(bookID))
	var seeds []int
	for _, e := range entries {
		if n, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".wav")); err == nil && strings.HasSuffix(e.Name(), ".wav") {
			seeds = append(seeds, n)
		}
	}
	slices.Sort(seeds)
	return seeds
}

func (l *Library) CandidateWAV(bookID string, seed int) (string, error) {
	p := filepath.Join(l.candidates(bookID), strconv.Itoa(seed)+".wav")
	if _, err := os.Stat(p); err != nil {
		return "", ErrNoVoice
	}
	return p, nil
}

func (l *Library) SaveCandidate(bookID string, seed int, wav []byte, sample string) error {
	dir := l.candidates(bookID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "text.txt"), []byte(sample), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, strconv.Itoa(seed)+".wav"), wav, 0o644)
}

func (l *Library) KeepCandidate(bookID string, seed int, name string) (string, error) {
	p, err := l.CandidateWAV(bookID, seed)
	if err != nil {
		return "", err
	}
	wav, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	text, err := os.ReadFile(filepath.Join(l.candidates(bookID), "text.txt"))
	if err != nil {
		return "", err
	}
	return l.Add(name, wav, string(text))
}

func (l *Library) ChapterAudio(bookID string, index int) (string, bool) {
	for _, ext := range []string{".opus", ".wav"} {
		p := filepath.Join(l.BookDir(bookID), "chapters", fmt.Sprintf("%05d%s", index, ext))
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

func (l *Library) ChapterBase(bookID string, index int) string {
	return filepath.Join(l.BookDir(bookID), "chapters", fmt.Sprintf("%05d", index))
}

func Tagged(text string) string {
	var sents []string
	for _, s := range sentRe.FindAllString(strings.Join(strings.Fields(text), " "), -1) {
		if s = strings.TrimSpace(s); s != "" {
			sents = append(sents, s)
		}
	}
	if len(sents) == 0 {
		return "<|speaker:0|>" + strings.TrimSpace(text)
	}
	groups := min(4, len(sents))
	var b strings.Builder
	for g := range groups {
		from, to := g*len(sents)/groups, (g+1)*len(sents)/groups
		if g > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "<|speaker:%d|>%s", g, strings.Join(sents[from:to], " "))
	}
	return b.String()
}

func Tags(refText string) map[int]bool {
	out := map[int]bool{}
	for _, m := range tagRe.FindAllStringSubmatch(refText, -1) {
		n, _ := strconv.Atoi(m[1])
		out[n] = true
	}
	return out
}

func (l *Library) Want(bookID string, index int) error {
	base := l.ChapterBase(bookID, index)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return err
	}
	return os.WriteFile(base+".want", nil, 0o644)
}

func (l *Library) Unwant(bookID string, index int) {
	_ = os.Remove(l.ChapterBase(bookID, index) + ".want")
}

func (l *Library) Wanted() map[string][]int {
	paths, _ := filepath.Glob(filepath.Join(l.books(), "*", "chapters", "*.want"))
	out := map[string][]int{}
	for _, p := range paths {
		var index int
		if _, err := fmt.Sscanf(filepath.Base(p), "%05d.want", &index); err == nil {
			book := filepath.Base(filepath.Dir(filepath.Dir(p)))
			out[book] = append(out[book], index)
		}
	}
	return out
}

func (l *Library) SaveParts(bookID string, index int, parts []time.Duration) error {
	secs := make([]float64, len(parts))
	for i, d := range parts {
		secs[i] = d.Seconds()
	}
	data, err := json.Marshal(secs)
	if err != nil {
		return err
	}
	return os.WriteFile(l.ChapterBase(bookID, index)+".parts.json", data, 0o644)
}

func (l *Library) ChapterTrack(ctx context.Context, bookID string, index int) ([]byte, error) {
	audio, ok := l.ChapterAudio(bookID, index)
	if !ok {
		return nil, os.ErrNotExist
	}
	base := l.ChapterBase(bookID, index)
	made, err := os.Stat(audio)
	if err != nil {
		return nil, err
	}
	if cached, err := os.Stat(base + ".track.json"); err == nil && !cached.ModTime().Before(made.ModTime()) {
		return os.ReadFile(base + ".track.json")
	}
	raw, err := os.ReadFile(audio)
	if err != nil {
		return nil, err
	}
	wav, err := ToWAV(ctx, raw)
	if err != nil {
		return nil, err
	}
	var segs []Segment
	text, err := os.ReadFile(base + ".json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(text, &segs); err != nil {
		return nil, err
	}
	var parts []time.Duration
	if data, err := os.ReadFile(base + ".parts.json"); err == nil {
		var secs []float64
		if err := json.Unmarshal(data, &secs); err == nil {
			for _, s := range secs {
				parts = append(parts, time.Duration(s*float64(time.Second)))
			}
		}
	}
	track, err := BuildTrack(wav, segs, parts)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(track)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(base+".track.json.tmp", data, 0o644); err == nil {
		_ = os.Rename(base+".track.json.tmp", base+".track.json")
	}
	return data, nil
}
