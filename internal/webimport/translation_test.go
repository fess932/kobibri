package webimport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fess932/novelkit/novel"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/source"
	"github.com/fess932/ntranslate/translate"
)

func fakeModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
			return
		}
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		user := req.Messages[len(req.Messages)-1].Content
		var src []string
		if err := json.Unmarshal([]byte(user[strings.LastIndex(user, "):\n")+3:]), &src); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ru := make([]string, len(src))
		for i, s := range src {
			ru[i] = "Перевод: " + strings.NewReplacer("Chapter", "Глава", "body text", "текст").Replace(s)
		}
		content, _ := json.Marshal(map[string]any{"paragraphs": ru})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}, "finish_reason": "stop"}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTranslatingImporter(t *testing.T, src *fakeSource, modelURL string) *Importer {
	t.Helper()
	im, _ := newImporter(t, src)
	im.model = llm.NewPool([]string{modelURL}, "test-model")
	im.translated = source.Wrap(src, filepath.Join(t.TempDir(), "translations"), translate.New(im.model))
	im.registry = &novel.Registry{}
	im.registry.Register(im.translated)
	return im
}

func TestTranslatedImportGrowsAChapterAtATime(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	model := fakeModelServer(t)
	im := newTranslatingImporter(t, src, model.URL)

	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if !first.New || first.Chapters != 1 || !strings.HasPrefix(first.Title, "Перевод:") {
		t.Fatalf("first import: %+v", first)
	}

	chapterOne := filepath.Join(im.translated.BookDir("soak-1"), "main", "c1.json")
	before, err := os.ReadFile(chapterOne)
	if err != nil {
		t.Fatal(err)
	}

	second, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if second.Chapters != 2 || second.Added != 1 || !second.Rebuilt {
		t.Fatalf("second import: %+v", second)
	}

	for im.translateRound(ctx) {
	}
	p, ok := im.TranslationProgress(mustSourceBookID(t, im))
	if !ok || p.Translated != 3 || p.Next != 0 {
		t.Fatalf("progress after the loop: %+v %v", p, ok)
	}
	if fetched := src.fetched; fetched != 3 {
		t.Errorf("each English chapter is downloaded once, got %d", fetched)
	}

	after, _ := os.ReadFile(chapterOne)
	if string(before) != string(after) {
		t.Error("a translated chapter changed after it was made; reading positions would move")
	}

	last, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if last.Rebuilt {
		t.Error("nothing new was translated, yet the book was assembled again")
	}
}

func TestTranslatorDownWaitsInsteadOfFailing(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 2}
	model := fakeModelServer(t)
	url := model.URL
	model.Close()
	im := newTranslatingImporter(t, src, url)

	_, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if !errors.Is(err, ErrTranslatorDown) {
		t.Fatalf("got %v, want ErrTranslatorDown", err)
	}
	if st := im.Translator(); !st.Down || st.URL != url {
		t.Fatalf("status %+v", st)
	}
	if src.fetched != 0 {
		t.Error("an English chapter was downloaded although nothing could translate it")
	}

	im.addPending(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if im.translateRound(ctx) {
		t.Fatal("a round with the model down made progress")
	}
	if got := im.PendingTranslations(ctx); len(got) != 1 {
		t.Fatalf("the waiting import was dropped: %v", got)
	}

	up := fakeModelServer(t)
	im.model.Clients()[0].BaseURL = up.URL
	if !im.translateRound(ctx) {
		t.Fatal("the model is back, yet nothing was translated")
	}
	if got := im.PendingTranslations(ctx); len(got) != 0 {
		t.Fatalf("still waiting: %v", got)
	}
	if im.Translator().Down {
		t.Error("still reported down")
	}
}

func mustSourceBookID(t *testing.T, im *Importer) int64 {
	t.Helper()
	list, err := im.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("imports: %v %v", list, err)
	}
	return list[0].SourceBookID
}
