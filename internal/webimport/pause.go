package webimport

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fess932/kobibri/internal/events"
)

func (im *Importer) Pause(ctx context.Context, bookID string) error {
	return im.setPaused(ctx, bookID, true)
}

func (im *Importer) Resume(ctx context.Context, bookID string) error {
	if err := im.setPaused(ctx, bookID, false); err != nil {
		return err
	}
	url, opts, err := im.linkOf(ctx, bookID)
	if err != nil {
		return err
	}
	if !im.Start(ctx, url, opts) {
		im.poke()
	}
	return nil
}

func (im *Importer) setPaused(ctx context.Context, bookID string, paused bool) error {
	res, err := im.store.Writer().ExecContext(ctx, `
		update web_imports set paused = ?
		where source_book_id in (select id from source_books where book_id = ?)`, paused, bookID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	im.events.Publish(events.Imports)
	return nil
}

func (im *Importer) paused(ctx context.Context, rawURL, editionID string) bool {
	var paused bool
	err := im.store.Reader().QueryRowContext(ctx,
		`select paused from web_imports where url = ? and edition_id = ?`, rawURL, editionID).Scan(&paused)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return paused
}

var errPaused = errors.New("that book is paused")
