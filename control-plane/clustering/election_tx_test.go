package clustering

import (
	"context"
	"database/sql/driver"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

type electionDBProvider struct {
	DbProviderStub
	db *bun.DB
}

func (p *electionDBProvider) GetConn(ctx context.Context) (*bun.Conn, error) {
	conn, err := p.db.Conn(ctx)
	return &conn, err
}

func newElectionTestService(t *testing.T) (*NodeInfoServicePG, sqlmock.Sqlmock) {
	t.Helper()
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	database := bun.NewDB(sqldb, pgdialect.New())
	t.Cleanup(func() { database.Close() })
	service := &NodeInfoServicePG{sqlService: NewPostgreSqlService(&electionDBProvider{db: database})}
	mock.ExpectBegin()
	return service, mock
}

func TestTryWriteAsMasterReturnsOnBadConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, mock := newElectionTestService(t)
		mock.ExpectQuery(`SELECT count\(\*\) FROM "election"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectExec(`UPDATE "election"`).WillReturnError(driver.ErrBadConn)
		mock.ExpectRollback()

		// Executing on the parent connection would block until the transaction deadline.
		start := time.Now()
		require.False(t, service.TryWriteAsMaster(&MasterMetadata{Name: "node"}))
		require.Less(t, time.Since(start), dbCallTimeout)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestElectionStatementsShareTransactionDeadline(t *testing.T) {
	for _, stalled := range []string{"count", "update"} {
		t.Run(stalled, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				service, mock := newElectionTestService(t)
				count := mock.ExpectQuery(`SELECT count\(\*\) FROM "election"`)
				if stalled == "count" {
					count.WillDelayFor(2 * dbCallTimeout).WillReturnError(sqlmock.ErrCancelled)
				} else {
					// The update must use only the time left after the count.
					count.WillDelayFor(dbCallTimeout / 2).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
					mock.ExpectExec(`UPDATE "election"`).WillDelayFor(2 * dbCallTimeout).WillReturnError(sqlmock.ErrCancelled)
				}
				mock.ExpectRollback()
				start := time.Now()
				require.False(t, service.TryWriteAsMaster(&MasterMetadata{Name: "node"}))
				require.Equal(t, dbCallTimeout, time.Since(start))
				require.NoError(t, mock.ExpectationsWereMet())
			})
		})
	}
}
