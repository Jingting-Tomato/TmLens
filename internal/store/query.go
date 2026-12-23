package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type queuedItem struct {
	sql  string
	args []any
}

type batchBuilder struct {
	items []queuedItem
}

func (b *batchBuilder) add(sql string, args ...any) {
	b.items = append(b.items, queuedItem{sql: sql, args: args})
}

func (b *batchBuilder) len() int { return len(b.items) }

func (s *Store) execBatch(ctx context.Context, b *batchBuilder) error {
	if len(b.items) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, it := range b.items {
		batch.Queue(it.sql, it.args...)
	}
	br := s.Pool.SendBatch(ctx, batch)
	defer br.Close()
	for range b.items {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}

func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}
