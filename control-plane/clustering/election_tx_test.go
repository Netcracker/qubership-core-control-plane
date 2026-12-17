package clustering

import (
	"context"
	"database/sql/driver"
	"testing"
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

func TestTryWriteAsMasterReturnsOnBadConnection(t *testing.T) {
	old := dbCallTimeout
	dbCallTimeout = 100 * time.Millisecond
	defer func() { dbCallTimeout = old }()

	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	database := bun.NewDB(sqldb, pgdialect.New())
	defer database.Close()
	service := &NodeInfoServicePG{sqlService: NewPostgreSqlService(&electionDBProvider{db: database})}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT count\(\*\) FROM "election"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(`UPDATE "election"`).WillReturnError(driver.ErrBadConn)
	mock.ExpectRollback()
	done := make(chan bool, 1)
	go func() { done <- service.TryWriteAsMaster(&MasterMetadata{Name: "node"}) }()
	select {
	case written := <-done:
		require.False(t, written)
	case <-time.After(2 * time.Second):
		t.Fatal("election did not return after database failure")
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
