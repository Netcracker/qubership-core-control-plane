package constancy

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang/mock/gomock"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

func mockTxStorage(t *testing.T) (*StorageImpl, sqlmock.Sqlmock) {
	t.Helper()
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	database := bun.NewDB(sqldb, pgdialect.New())
	t.Cleanup(func() { database.Close() })
	provider := getMockDBProvider(gomock.NewController(t))
	provider.EXPECT().GetConn(gomock.Any()).DoAndReturn(func(ctx context.Context) (*bun.Conn, error) {
		conn, err := database.Conn(ctx)
		return &conn, err
	})
	return &StorageImpl{DbProvider: provider, PGQuery: &PGQueryWrapperImpl{}, PGConn: &PGConnWrapperImpl{}, PGTx: &PGTxWrapperImpl{}}, mock
}

func TestStorageTransactions(t *testing.T) {
	entity := &domain.Namespace{Namespace: "example"}
	for _, test := range []struct {
		name  string
		write func(*StorageImpl) error
	}{
		{"single", func(s *StorageImpl) error { return s.SaveNamespace(entity) }},
		{"batch", func(s *StorageImpl) error {
			return s.WithTxBatch(func(b BatchStorage) error { return b.Insert([]any{entity}) })
		}},
	} {
		t.Run(test.name+"/bad connection", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, mock := mockTxStorage(t)
				mock.ExpectBegin()
				mock.ExpectExec("INSERT").WillReturnError(driver.ErrBadConn)
				mock.ExpectRollback()
				start := time.Now()
				require.ErrorIs(t, test.write(s), driver.ErrBadConn)
				require.Less(t, time.Since(start), storageTxTimeout)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		})
		t.Run(test.name+"/deadline", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, mock := mockTxStorage(t)
				mock.ExpectBegin()
				mock.ExpectExec("INSERT").WillDelayFor(2 * storageTxTimeout).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectRollback()
				start := time.Now()
				require.Error(t, test.write(s))
				require.Equal(t, storageTxTimeout, time.Since(start))
				require.NoError(t, mock.ExpectationsWereMet())
			})
		})
		t.Run(test.name+"/commit failure", func(t *testing.T) {
			s, mock := mockTxStorage(t)
			failure := errors.New("commit failed")
			mock.ExpectBegin()
			mock.ExpectExec("INSERT").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(failure)
			require.ErrorIs(t, test.write(s), failure)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestStorageReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, mock := mockTxStorage(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT").WillDelayFor(2 * storageTxTimeout).WillReturnError(sqlmock.ErrCancelled)
		mock.ExpectRollback()
		start := time.Now()
		_, err := s.FindCompositeSatelliteByNamespace("example")
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
		require.Equal(t, storageTxTimeout, time.Since(start))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestBatchSharesTransactionDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, mock := mockTxStorage(t)
		mock.ExpectBegin()
		mock.ExpectExec("INSERT").WillDelayFor(storageTxTimeout / 2).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("DELETE").WillDelayFor(storageTxTimeout).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectRollback()
		start := time.Now()
		err := s.WithTxBatch(func(b BatchStorage) error {
			entities := []any{&domain.Namespace{Namespace: "example"}}
			if err := b.Insert(entities); err != nil {
				return err
			}
			return b.Delete(entities)
		})
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
		require.Equal(t, storageTxTimeout, time.Since(start))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGenerateDoesNotPublishIDOnCommitFailure(t *testing.T) {
	s, mock := mockTxStorage(t)
	failure := errors.New("commit failed")
	mock.ExpectBegin()
	mock.ExpectQuery("select nextval").WillReturnRows(sqlmock.NewRows([]string{"nextval"}).AddRow(42))
	mock.ExpectCommit().WillReturnError(failure)
	cluster := &domain.Cluster{}
	require.ErrorIs(t, s.Generate(cluster), failure)
	require.Zero(t, cluster.GetId())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMigrationLockDeadline(t *testing.T) {
	for _, test := range []struct {
		name     string
		delay    time.Duration
		wantWait time.Duration
		wantErr  error
	}{
		{"released after ordinary transaction deadline", time.Minute, time.Minute, nil},
		{"stalled query", 2 * migrationLockTimeout, migrationLockTimeout, sqlmock.ErrCancelled},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, mock := mockTxStorage(t)
				conn, err := s.DbProvider.GetConn(t.Context())
				require.NoError(t, err)
				defer conn.Close()
				mock.ExpectBegin()
				tx, err := conn.BeginTx(t.Context(), nil)
				require.NoError(t, err)
				mock.ExpectExec("insert into").WillDelayFor(test.delay).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectRollback()
				start := time.Now()
				require.ErrorIs(t, acquireMigrationLock(t.Context(), &tx), test.wantErr)
				require.Equal(t, test.wantWait, time.Since(start))
				require.NoError(t, tx.Rollback())
				require.NoError(t, mock.ExpectationsWereMet())
			})
		})
	}
}
