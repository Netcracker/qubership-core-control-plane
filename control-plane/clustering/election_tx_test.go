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

func TestElectionRequiresCommittedLease(t *testing.T) {
	for _, failure := range []string{"commit", "read back", "other master"} {
		t.Run(failure, func(t *testing.T) {
			service, mock := newElectionTestService(t)
			mock.ExpectQuery(`SELECT count\(\*\) FROM "election"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			mock.ExpectExec(`UPDATE "election"`).WillReturnResult(sqlmock.NewResult(0, 1))
			commit := mock.ExpectCommit()
			switch failure {
			case "commit":
				commit.WillReturnError(sqlMockError)
			case "read back":
				mock.ExpectBegin()
				mock.ExpectQuery("SELECT").WillReturnError(sqlMockError)
				mock.ExpectRollback()
			case "other master":
				mock.ExpectBegin()
				mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(42, "other-node"))
				mock.ExpectCommit()
			}
			record := &MasterMetadata{Name: "node"}
			require.False(t, service.TryWriteAsMaster(record))
			require.Zero(t, record.Id)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestCreateElectionTableDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sqldb, mock, err := sqlmock.New()
		require.NoError(t, err)
		database := bun.NewDB(sqldb, pgdialect.New())
		defer database.Close()
		service := NewPostgreSqlService(&electionDBProvider{db: database})
		conn, err := service.Conn()
		require.NoError(t, err)
		defer conn.Close()
		mock.ExpectExec("CREATE TABLE").WillDelayFor(2 * dbCallTimeout).WillReturnResult(sqlmock.NewResult(0, 0))
		start := time.Now()
		_, err = service.CreateElectionTable(conn)
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
		require.Equal(t, dbCallTimeout, time.Since(start))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
