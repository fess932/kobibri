package webimport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fess932/novelkit/novel"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/source"
	"github.com/fess932/ntranslate/translate"
)

func fakeModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	return fakeModelServerSaying(t, func() string { return "Перевод: " })
}

func fakeModelServerSaying(t *testing.T, prefix func() string) *httptest.Server {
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
			ru[i] = prefix() + strings.NewReplacer("Chapter", "Глава", "body text", "текст").Replace(s)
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
	tr := translate.New(im.model)
	tr.Progress = im.onStep
	ts := source.Wrap(src, filepath.Join(t.TempDir(), "translations"), tr)
	im.translated = map[string]*source.Translated{ts.ID(): ts}
	im.registry = &novel.Registry{}
	im.registry.Register(ts)
	return im
}

func translatedOf(im *Importer) *source.Translated {
	for _, ts := range im.translated {
		return ts
	}
	return nil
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

	chapterOne := filepath.Join(translatedOf(im).BookDir("soak-1"), "main", "c1.json")
	if _, err := os.Stat(chapterOne); err == nil {
		t.Fatal("a new book translated a chapter before its turn in the queue")
	}
	if _, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"}); err != nil {
		t.Fatal(err)
	}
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

	for progressed, _ := im.translateRound(ctx); progressed; progressed, _ = im.translateRound(ctx) {
	}
	p, ok := im.TranslationProgress(ctx, mustSourceBookID(t, im))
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
	if progressed, _ := im.translateRound(ctx); progressed {
		t.Fatal("a round with the model down made progress")
	}
	if got := im.PendingTranslations(ctx); len(got) != 1 {
		t.Fatalf("the waiting import was dropped: %v", got)
	}

	up := fakeModelServer(t)
	im.model.Clients()[0].BaseURL = up.URL
	if progressed, _ := im.translateRound(ctx); !progressed {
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

func TestRunningImportShowsTheTranslationStage(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	release := make(chan struct{})
	model := fakeModelServer(t)
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models") {
			<-release
		}
		req, _ := http.NewRequest(r.Method, model.URL+r.URL.Path, r.Body)
		req.Header = r.Header
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(gate.Close)
	im := newTranslatingImporter(t, src, model.URL)
	if _, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"}); err != nil {
		t.Fatal(err)
	}
	im.model.Clients()[0].BaseURL = gate.URL

	done := make(chan error, 1)
	go func() {
		_, err := im.run(ctx, fakeURL, ImportOptions{EditionID: "main"})
		done <- err
	}()

	deadline := time.Now().Add(5 * time.Second)
	var st Status
	for time.Now().Before(deadline) {
		if running := im.Running(); len(running) == 1 && running[0].Phase == "translate" {
			st = running[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if st.Phase != "translate" || st.Chapter != 1 || st.Chapters != 3 || st.Pieces != 1 || st.Attempt != 1 {
		t.Fatalf("status while translating: %+v", st)
	}
	if running := im.Running(); running[0].Translated != 1 {
		t.Errorf("after the chapter: %+v", running[0])
	}
}

func TestBookThatCannotBeReadIsRetriedSoon(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	model := fakeModelServer(t)
	im := newTranslatingImporter(t, src, model.URL)
	if _, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"}); err != nil {
		t.Fatal(err)
	}
	src.failChapters = errors.New("lookup chrome: no such host")
	progressed, stuck := im.translateRound(ctx)
	if progressed || !stuck {
		t.Fatalf("progressed %v, stuck %v: a book that could not be read waits the long idle", progressed, stuck)
	}
}

func TestTheTopOfTheTranslationQueueGoesFirst(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 4}
	model := fakeModelServer(t)
	im := newTranslatingImporter(t, src, model.URL)
	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := im.Import(ctx, "https://example.test/book/soak-2", ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	translated := func() map[string]int {
		out := map[string]int{}
		list, _ := im.List(ctx)
		for _, it := range list {
			if it.Translation != nil {
				out[it.BookID] = it.Translation.Translated
			}
		}
		return out
	}
	if progressed, _ := im.translateRound(ctx); !progressed {
		t.Fatal("nothing translated")
	}
	if got := translated(); got[first.BookID] != 1 || got[second.BookID] != 0 {
		t.Fatalf("the first import is first in line: %v", got)
	}
	queue, err := im.TranslationQueue(ctx)
	if err != nil || len(queue) != 2 || queue[0].BookID != first.BookID {
		t.Fatalf("queue %+v, %v", queue, err)
	}
	if err := im.MoveInQueue(ctx, QueueTranslate, second.BookID, true); err != nil {
		t.Fatal(err)
	}
	if err := im.MoveInQueue(ctx, QueueTranslate, second.BookID, true); err != nil {
		t.Fatal("moving the top book up must do nothing:", err)
	}
	if queue, _ := im.TranslationQueue(ctx); queue[0].BookID != second.BookID || queue[1].BookID != first.BookID {
		t.Fatalf("not moved: %+v", queue)
	}
	if progressed, _ := im.translateRound(ctx); !progressed {
		t.Fatal("nothing translated")
	}
	if got := translated(); got[first.BookID] != 1 || got[second.BookID] != 1 {
		t.Fatalf("the moved book did not go first: %v", got)
	}
}

func TestCheckingForNewChaptersLeavesTranslationToTheQueue(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	model := fakeModelServer(t)
	im := newTranslatingImporter(t, src, model.URL)
	if _, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"}); err != nil {
		t.Fatal(err)
	}

	im.RefreshAll(ctx)

	p, err := translatedOf(im).Progress(ctx, "soak-1", "main", 0, 0)
	if err != nil || p.Translated != 0 {
		t.Fatalf("the refresh translated: %+v %v", p, err)
	}
}

func TestANewBookIsInTheQueueAtOnce(t *testing.T) {
	ctx := context.Background()
	im := newTranslatingImporter(t, &fakeSource{chapters: 3}, fakeModelServer(t).URL)
	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main", ToChapter: 1})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := im.TranslationQueue(ctx)
	if err != nil || len(queue) != 1 || queue[0].Translation.Next != 1 {
		t.Fatalf("a new book waits outside the queue: %+v %v", queue, err)
	}
	if err := im.StartRange(ctx, first.BookID, 1, 3); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); im.Busy(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the range change did not finish")
		}
	}
	if queue, _ := im.TranslationQueue(ctx); len(queue) != 1 || queue[0].Translation.Total != 3 {
		t.Fatalf("the queue does not see the wider range: %+v", queue)
	}
}

func TestARangeChangeShowsAtOnceWhileTheBookIsBusy(t *testing.T) {
	ctx := context.Background()
	im := newTranslatingImporter(t, &fakeSource{chapters: 3}, fakeModelServer(t).URL)
	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main", ToChapter: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !im.runner.acquire(fakeURL, "main") {
		t.Fatal("hold the book busy")
	}
	if err := im.StartRange(ctx, first.BookID, 1, 3); err != nil {
		t.Fatal(err)
	}
	if p, ok := im.TranslationProgress(ctx, mustSourceBookID(t, im)); !ok || p.Total != 3 {
		t.Fatalf("progress after the range change: %+v %v", p, ok)
	}

	if _, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main", ToChapter: 1}); err != nil {
		t.Fatal(err)
	}
	if list, _ := im.List(ctx); len(list) != 1 || list[0].ToChapter != 3 {
		t.Fatalf("a pass that began before the change put the old range back: %+v", list)
	}
}
