package webimport

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fess932/kobibri/internal/audiobook"
)

func silentWAV(seconds float64) []byte {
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

func TestVoicingRunsOnlyWhenSwitchedOnAndVoicesEveryTranslatedChapter(t *testing.T) {
	ctx := context.Background()
	model := fakeModelServerSaying(t, func() string { return "Перевод: " })
	im := newTranslatingImporter(t, &fakeSource{chapters: 2}, model.URL)
	res, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for progressed, _ := im.translateRound(ctx); progressed; progressed, _ = im.translateRound(ctx) {
	}

	var calls atomic.Int32
	tts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input string `json:"input"`
			Ref   string `json:"speaker_ref_b64"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Ref == "" || !strings.Contains(req.Input, "<|speaker:0|>") {
			t.Errorf("a chapter was voiced without the book's voice: %+v", req)
		}
		calls.Add(1)
		if v := im.Voicing(); v == nil || v.Phase != "voicing" || v.Parts == 0 || v.Title == "" {
			t.Errorf("progress while voicing: %+v", v)
		}
		_, _ = w.Write(silentWAV(float64(len([]rune(req.Input))) / 20))
	}))
	defer tts.Close()
	im.tts = &audiobook.TTS{URL: tts.URL, Model: "drama"}

	if did, _ := im.voiceRound(ctx, false); did {
		t.Fatal("voiced a book nobody switched on")
	}
	if err := im.SetVoicing(ctx, res.BookID, true); err != nil {
		t.Fatal(err)
	}
	if did, _ := im.voiceRound(ctx, false); did {
		t.Fatal("voiced a book with no voice chosen")
	}
	id, err := im.library.Add("Голос", silentWAV(3), "Раз. Два. Три. Четыре.")
	if err != nil {
		t.Fatal(err)
	}
	if err := im.UseVoice(res.BookID, id); err != nil {
		t.Fatal(err)
	}
	if err := im.SetVoicing(ctx, res.BookID, false); err != nil {
		t.Fatal(err)
	}
	if err := im.VoiceChapter(ctx, res.BookID, 2); err != nil {
		t.Fatal(err)
	}
	if st, _ := im.VoiceState(ctx, res.BookID); !st.Wanted[2] {
		t.Error("the asked chapter is not shown as queued")
	}
	if did, _ := im.voiceRound(ctx, true); !did {
		t.Fatal("the asked chapter was not voiced")
	}
	if st, _ := im.VoiceState(ctx, res.BookID); !st.Voiced[2] || st.Voiced[1] || st.Wanted[2] {
		t.Errorf("after the asked chapter: %+v", st)
	}
	if did, _ := im.voiceRound(ctx, false); did {
		t.Error("voiced a book switched off")
	}
	if err := im.SetVoicing(ctx, res.BookID, true); err != nil {
		t.Fatal(err)
	}
	rounds := 0
	for did, stuck := im.voiceRound(ctx, false); did; did, stuck = im.voiceRound(ctx, false) {
		if stuck {
			t.Fatal("stuck")
		}
		rounds++
	}
	st, err := im.VoiceState(ctx, res.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if rounds != 1 || !st.Voiced[1] || !st.Voiced[2] || !st.Voicing || st.Voice == nil || st.Voice.ID != id {
		t.Errorf("after voicing: rounds %d, state %+v", rounds, st)
	}
	if im.Voicing() != nil {
		t.Error("progress left behind after voicing")
	}
	if calls.Load() == 0 {
		t.Error("the voice model was never asked")
	}
	if did, _ := im.voiceRound(ctx, false); did {
		t.Error("voiced a chapter twice")
	}
}
