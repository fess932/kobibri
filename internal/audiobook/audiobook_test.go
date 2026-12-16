package audiobook

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fess932/ntranslate/llm"
)

func texts(ps []piece) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.text)
	}
	return out
}

func TestPiecesCutAtDashesQuotesAndMessages(t *testing.T) {
	cases := map[string][]string{
		"— Помни. Мы — люди! — сказал он.": {"Помни. Мы", "люди!", "сказал он."},
		"*БАХ*": {"Бах!"},
		"— …":   nil,
		".":     nil,
		"Феликс кашлянул: «П-привет».":   {"Феликс кашлянул:", "П-привет"},
		"<Здравствуйте, мистер Ариэль.>": {"Здравствуйте, мистер Ариэль."},
		"**Меню квестов**":               {"Меню квестов"},
	}
	for in, want := range cases {
		if got := texts(pieces(in)); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("pieces(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFixCapsLowersShoutingKeepsAbbreviations(t *testing.T) {
	cases := map[string]string{
		"— НЕ ПАРИСЬ С МАКИЯЖЕМ!":             "— Не парись с макияжем!",
		"Патроны НАТО.":                       "Патроны НАТО.",
		"Я разобрался с ПОЧТИ всем.":          "Я разобрался с ПОЧТИ всем.",
		"Кхм! НЕ ПАРИСЬ И НЕ ОБЩАЙСЯ С НИМИ!": "Кхм! Не парись и не общайся с ними!",
		"УБЕРИТЕ ЕГО! ВЫВЕДИТЕ ЕГО ОТСЮДА!":   "Уберите его! Выведите его отсюда!",
	}
	for in, want := range cases {
		if got := fixCaps(in); got != want {
			t.Errorf("fixCaps(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpeechMarksFollowRussianDialogue(t *testing.T) {
	p := "— Помни. Мы — люди! — сказал он. — Иди."
	if got := speechMarks(p, pieces(p)); !equal(got, []bool{true, true, false, true}) {
		t.Errorf("dialogue: %v", got)
	}
	p = "Его «бомба» упала. Он сказал: «Ой!»"
	if got := speechMarks(p, pieces(p)); !equal(got, []bool{false, false, false, true}) {
		t.Errorf("quotes: %v", got)
	}
}

func equal(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMarkAlternatesTurnsAndKeepsTheTitleNarrated(t *testing.T) {
	segs := Mark("Глава 1. Нечто", []string{
		"Король поднял руку.",
		"— УБЕРИТЕ ЕГО! — скомандовал король.",
		"— Это не моя вина!",
		"*БАХ*",
	})
	want := []Segment{
		{0, "Глава 1. Нечто", 0}, {0, "Король поднял руку.", 1},
		{1, "Уберите его!", 2}, {0, "скомандовал король.", 2},
		{2, "Это не моя вина!", 3}, {0, "Бах!", 4},
	}
	if len(segs) != len(want) {
		t.Fatalf("got %+v", segs)
	}
	for i := range want {
		if segs[i] != want[i] {
			t.Errorf("segment %d = %+v, want %+v", i, segs[i], want[i])
		}
	}
}

func TestSampleTagsThreeShortSentences(t *testing.T) {
	s := Sample("Феликс попал в другой мир. Он убил короля. Потом встретил предка, который сказал ему очень длинную речь о проклятии, наследии и всём остальном на свете. Дальше лишнее.")
	if strings.Count(s, "<|speaker:") != 3 || !strings.HasPrefix(s, "<|speaker:0|>Феликс") || strings.Contains(s, "лишнее") || len([]rune(s)) > 3*85+50 {
		t.Errorf("sample: %q", s)
	}
	if strings.Count(Sample("Одно предложение."), "<|speaker:") != 3 {
		t.Error("a short annotation must still give three tags")
	}
	if Tagged("Раз. Два.") != "<|speaker:0|>Раз. <|speaker:1|>Два." {
		t.Errorf("tagged: %q", Tagged("Раз. Два."))
	}
}

type fakeModel func(user string) string

func (f fakeModel) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	return llm.Usage{}, json.Unmarshal([]byte(f(user)), out)
}

func TestSpellNumbersAcceptsOnlyFaithfulAnswers(t *testing.T) {
	segs := []Segment{{Text: "Глава 1. Начало"}, {Text: "Без чисел."}, {Tag: 1, Text: "У меня 15 человек."}}
	m := fakeModel(func(user string) string {
		if !strings.Contains(user, "[0]") || strings.Contains(user, "[1]") {
			t.Errorf("asked about %q", user)
		}
		return `{"t": {"0": "Глава первая. Начало", "2": "У меня совсем другой текст"}}`
	})
	got, err := SpellNumbers(context.Background(), m, segs)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Text != "Глава первая. Начало" || got[2].Text != "У меня 15 человек." {
		t.Errorf("got %+v", got)
	}
}

func wav(seconds float64) []byte {
	const rate = 1000
	data := make([]byte, int(seconds*rate)*2)
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+len(data)))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

func TestJoinAddsPausesAndKeepsTheFormat(t *testing.T) {
	out, err := Join([][]byte{wav(1), wav(2)}, 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := Duration(out); d != 4*time.Second {
		t.Errorf("duration %v", d)
	}
}

func TestChapterSendsReferenceAndMapsMissingTags(t *testing.T) {
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/tts" || req.Model != "drama" || req.Ref == "" || req.RefText == "" {
			t.Errorf("request %s %+v", r.URL.Path, req)
		}
		inputs = append(inputs, req.Input)
		_, _ = w.Write(wav(float64(len([]rune(tagRe.ReplaceAllString(req.Input, "")))) / 14))
	}))
	defer srv.Close()
	tts := &TTS{URL: srv.URL, Model: "drama"}
	out, parts, err := tts.Chapter(context.Background(), []Segment{{Text: "Он вошёл."}, {Tag: 2, Text: "Кто здесь?"}}, wav(3), "<|speaker:0|>Раз. <|speaker:1|>Два.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0] != "<|speaker:0|>Он вошёл. <|speaker:0|>Кто здесь?" {
		t.Errorf("inputs %q", inputs)
	}
	if d, err := Duration(out); err != nil || len(parts) != 1 || d != parts[0]+partPause {
		t.Errorf("audio %v, parts %v, err %v", d, parts, err)
	}
}

func TestLibraryKeepsVoicesAndRefusesToDeleteOneInUse(t *testing.T) {
	l := &Library{Root: t.TempDir()}
	if _, err := l.Add("long", wav(31), "Текст."); err != ErrTooLong {
		t.Errorf("a 31 s sample: %v", err)
	}
	id, err := l.Add("Голос", wav(5), "Раз. Два. Три.")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.SetBookVoice("book1", id); err != nil {
		t.Fatal(err)
	}
	if l.BookVoice("book1") != id {
		t.Error("book voice not kept")
	}
	vs, _ := l.Voices()
	if len(vs) != 1 || vs[0].Name != "Голос" || len(vs[0].Books) != 1 || !strings.HasPrefix(vs[0].Text, "<|speaker:0|>Раз.") {
		t.Errorf("voices %+v", vs)
	}
	if err := l.Delete(id); err != ErrVoiceUsed {
		t.Errorf("delete in use: %v", err)
	}
	if err := l.SaveCandidate("book1", 3, wav(2), "<|speaker:0|>Проба."); err != nil {
		t.Fatal(err)
	}
	kept, err := l.KeepCandidate("book1", 3, "Кандидат")
	if err != nil || kept == id {
		t.Fatalf("keep: %v", err)
	}
	if err := l.Delete(kept); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(l.voiceDir(kept)); !os.IsNotExist(err) {
		t.Error("deleted voice still on disk")
	}
}

func TestAChapterTrackIsBuiltOnceAndKept(t *testing.T) {
	l := &Library{Root: t.TempDir()}
	base := l.ChapterBase("b", 1)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(base+".wav", pcmWAV(1000, 2, 0.5, 2), 0o644)
	_ = os.WriteFile(base+".json", []byte(`[{"tag":0,"text":"Глава 1"},{"tag":0,"text":"Раз. Два.","p":1}]`), 0o644)
	if err := l.SaveParts("b", 1, []time.Duration{4500 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	data, err := l.ChapterTrack(context.Background(), "b", 1)
	if err != nil || !strings.Contains(string(data), `"text":"Два."`) {
		t.Fatalf("track %s, %v", data, err)
	}
	if _, err := os.Stat(base + ".track.json"); err != nil {
		t.Error("the track was not kept")
	}
	if _, err := l.ChapterTrack(context.Background(), "b", 2); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unvoiced chapter: %v", err)
	}
}
