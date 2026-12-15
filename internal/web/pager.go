package web

import (
	"net/http"
	"net/url"
	"strconv"
)

const pageSize = 50

type pager struct {
	Page     int
	Pages    int
	PrevHref string
	NextHref string
}

func pageNumber(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("page"))
	return max(n, 1)
}

func newPager(r *http.Request, total int) pager {
	p := pager{Page: pageNumber(r), Pages: max((total+pageSize-1)/pageSize, 1)}
	p.Page = min(p.Page, p.Pages)
	q := r.URL.Query()
	q.Del("ok")
	q.Del("err")
	href := func(n int) string {
		if n == 1 {
			q.Del("page")
		} else {
			q.Set("page", strconv.Itoa(n))
		}
		if len(q) == 0 {
			return r.URL.Path
		}
		return r.URL.Path + "?" + q.Encode()
	}
	if p.Page > 1 {
		p.PrevHref = href(p.Page - 1)
	}
	if p.Page < p.Pages {
		p.NextHref = href(p.Page + 1)
	}
	return p
}

func paginate[T any](r *http.Request, items []T) ([]T, pager) {
	p := newPager(r, len(items))
	from := min((p.Page-1)*pageSize, len(items))
	return items[from:min(from+pageSize, len(items))], p
}

func keepListPage(r *http.Request, path string) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Path != path {
		return path
	}
	q := url.Values{}
	for _, k := range []string{"tab", "page"} {
		if v := ref.Query().Get(k); v != "" && v != importsAdd {
			q.Set(k, v)
		}
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}
