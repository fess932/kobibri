package ranobelib

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	DefaultBase = "https://api.cdnlibs.org/api"
	siteID      = "3"
)

var (
	ErrToken    = errors.New("ranobelib: the token was refused; paste a fresh one")
	ErrNoBook   = errors.New("ranobelib: no such book")
	ErrThrottle = errors.New("ranobelib: too many requests")
)

type Client struct {
	HTTP  *http.Client
	Base  string
	Token string
}

type Book struct {
	ID   int    `json:"id"`
	Slug string `json:"slug_url"`
	Name string `json:"rus_name"`
}

type Remote struct {
	ID     int    `json:"id"`
	Volume string `json:"volume"`
	Number string `json:"number"`
	Name   string `json:"name"`
}

type Chapter struct {
	Volume     string
	Number     string
	Name       string
	Paragraphs []string
}

var bookPath = regexp.MustCompile(`/book/([0-9]+--[^/?#]+|[0-9]+)`)

func SlugOf(link string) (string, bool) {
	link = strings.TrimSpace(link)
	if m := bookPath.FindStringSubmatch(link); m != nil {
		return m[1], true
	}
	if regexp.MustCompile(`^[0-9]+(--[\w-]+)?$`).MatchString(link) {
		return link, true
	}
	return "", false
}

func (c *Client) Book(ctx context.Context, slug string) (Book, error) {
	var out struct {
		Data Book `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/manga/"+url.PathEscape(slug), nil, &out)
	if err == nil && out.Data.ID == 0 {
		err = ErrNoBook
	}
	return out.Data, err
}

func (c *Client) Chapters(ctx context.Context, slug string) ([]Remote, error) {
	var out struct {
		Data []Remote `json:"data"`
	}
	err := c.do(ctx, http.MethodGet, "/manga/"+url.PathEscape(slug)+"/chapters", nil, &out)
	return out.Data, err
}

func (c *Client) Create(ctx context.Context, bookID int, ch Chapter) error {
	body := map[string]any{
		"manga_id":     bookID,
		"volume":       ch.Volume,
		"number":       ch.Number,
		"name":         ch.Name,
		"branch_id":    nil,
		"content":      Doc(ch.Paragraphs),
		"attachments":  []any{},
		"publish_at":   nil,
		"teams":        []any{},
		"pages":        []any{},
		"expired_type": 0,
	}
	return c.do(ctx, http.MethodPost, "/chapters", body, nil)
}

func Doc(paragraphs []string) map[string]any {
	blocks := make([]any, 0, len(paragraphs))
	for _, p := range paragraphs {
		var inline []any
		for i, line := range strings.Split(p, "\n") {
			if i > 0 {
				inline = append(inline, map[string]any{"type": "hardBreak"})
			}
			if line = strings.TrimSpace(line); line != "" {
				inline = append(inline, map[string]any{"type": "text", "text": line})
			}
		}
		block := map[string]any{"type": "paragraph"}
		if len(inline) > 0 {
			block["content"] = inline
		}
		blocks = append(blocks, block)
	}
	return map[string]any{"type": "doc", "content": blocks}
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	base := c.Base
	if base == "" {
		base = DefaultBase
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Site-Id", siteID)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.Token))
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrToken
	case resp.StatusCode == http.StatusNotFound:
		return ErrNoBook
	case resp.StatusCode == http.StatusTooManyRequests:
		return ErrThrottle
	case resp.StatusCode >= 300:
		return fmt.Errorf("ranobelib: %s %s: %d %s", method, path, resp.StatusCode, problem(raw))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func problem(raw []byte) string {
	var e struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	if json.Unmarshal(raw, &e) != nil {
		if len(raw) > 200 {
			raw = raw[:200]
		}
		return string(raw)
	}
	parts := []string{e.Message}
	for field, msgs := range e.Errors {
		parts = append(parts, field+": "+strings.Join(msgs, "; "))
	}
	return strings.Join(parts, " | ")
}
