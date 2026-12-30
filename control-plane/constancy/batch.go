package constancy

import (
	"context"

	"github.com/uptrace/bun"
)

type PgBatchStorage struct {
	ctx context.Context
	tx  *bun.Tx
}

func (s *PgBatchStorage) Insert(entities []interface{}) error {
	for _, entity := range entities {
		_, err := s.tx.NewInsert().Model(entity).Exec(s.ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *PgBatchStorage) Update(entities []interface{}) error {
	// Update one row at a time to preserve unique constraints.
	for _, entity := range entities {
		_, err := s.tx.NewUpdate().Model(entity).WherePK().Exec(s.ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *PgBatchStorage) Delete(entities []interface{}) error {
	for _, entity := range entities {
		_, err := s.tx.NewDelete().Model(entity).WherePK().Exec(s.ctx)
		if err != nil {
			return err
		}
	}
	return nil
}
