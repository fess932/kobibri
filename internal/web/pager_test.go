package web

import (
	"net/http/httptest"
	"testing"
)

func TestPaginateCutsFiftyAndKeepsTheFilters(t *testing.T) {
	items := make([]int, 120)
	for i := range items {
		items[i] = i
	}
	got, p := paginate(httptest.NewRequest("GET", "/library?q=маг&page=2&ok=flash.x", nil), items)
	if len(got) != 50 || got[0] != 50 || p.Page != 2 || p.Pages != 3 {
		t.Fatalf("page 2: %d items from %d, %+v", len(got), got[0], p)
	}
	if p.PrevHref != "/library?q=%D0%BC%D0%B0%D0%B3" || p.NextHref != "/library?page=3&q=%D0%BC%D0%B0%D0%B3" {
		t.Errorf("links %q %q: keep the filters, drop the flash", p.PrevHref, p.NextHref)
	}
	if got, p := paginate(httptest.NewRequest("GET", "/x?page=9", nil), items); len(got) != 20 || p.Page != 3 || p.NextHref != "" {
		t.Errorf("a page past the end shows the last: %d items, %+v", len(got), p)
	}
	if got, p := paginate(httptest.NewRequest("GET", "/x", nil), []int{}); len(got) != 0 || p.Pages != 1 {
		t.Errorf("empty list: %+v", p)
	}
}

func TestARedirectReturnsToThePageOfTheList(t *testing.T) {
	r := httptest.NewRequest("POST", "/imports/b/chapters/3/retranslate", nil)
	r.Header.Set("Referer", "https://books.example/imports/b/publish?page=4")
	if got := keepListPage(r, "/imports/b/publish"); got != "/imports/b/publish?page=4" {
		t.Errorf("got %q", got)
	}
	r.Header.Set("Referer", "https://books.example/imports?tab=web&page=2")
	if got := keepListPage(r, "/imports"); got != "/imports?page=2&tab=web" {
		t.Errorf("got %q", got)
	}
}
