package clustering

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/db"
	"github.com/uptrace/bun"
	"time"
)

var dbCallTimeout = 5 * time.Second

var ctx = context.Background()

type SqlService interface {
	CreateElectionTable(cnn *bun.Conn) (sql.Result, error)
	InsertRecordOutdated(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error)
	InsertRecord(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error)
	DeleteAllRecords(ctx context.Context, tx *bun.Tx) (int64, error)
	DeleteNotInternalRecords(ctx context.Context, tx *bun.Tx) (int64, error)
	UpdateMasterRecord(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error)
	ShiftSyncClock(ctx context.Context, tx *bun.Tx, d time.Duration) (int64, error)
	ResetSyncClock(ctx context.Context, tx *bun.Tx, recordName string) (int64, error)
	GetMaster(ctx context.Context, tx *bun.Tx) (*MasterMetadata, error)
	Count(ctx context.Context, tx *bun.Tx) (int, error)
	WithTx(f func(ctx context.Context, tx *bun.Tx) error) error
	Conn() (*bun.Conn, error)
}

type PostgreSqlService struct {
	dbProvider db.DBProvider
}

func newDBContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), dbCallTimeout)
}

func NewPostgreSqlService(dbProvider db.DBProvider) *PostgreSqlService {
	return &PostgreSqlService{
		dbProvider: dbProvider,
	}
}

func (p *PostgreSqlService) CreateElectionTable(cnn *bun.Conn) (sql.Result, error) {
	ctx, cancel := newDBContext()
	defer cancel()
	return cnn.NewCreateTable().Model(&MasterMetadata{}).IfNotExists().Exec(ctx)
}

func (p *PostgreSqlService) InsertRecordOutdated(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error) {
	res, err := tx.NewInsert().Model(record).Value("sync_clock", "now() - interval '1 hour'").Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) InsertRecord(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error) {
	res, err := tx.NewInsert().
		Model(record).
		Value("sync_clock", "now() + interval '60 second'").
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) DeleteAllRecords(ctx context.Context, tx *bun.Tx) (int64, error) {
	res, err := tx.NewDelete().Model(&MasterMetadata{}).Where("id = id").Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) DeleteNotInternalRecords(ctx context.Context, tx *bun.Tx) (int64, error) {
	res, err := tx.NewDelete().Model(&MasterMetadata{}).Where("name <> ?", "internal").Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) UpdateMasterRecord(ctx context.Context, tx *bun.Tx, record *MasterMetadata) (int64, error) {
	res, err := tx.NewUpdate().Model(record).
		Value("sync_clock", "now() + interval '60 second'").
		Where("sync_clock < now() OR namespace != ?", record.Namespace).
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) ShiftSyncClock(ctx context.Context, tx *bun.Tx, d time.Duration) (int64, error) {
	query := fmt.Sprintf("UPDATE %s SET sync_clock = now() + interval '%.0f second';", ElectionTableName, d.Seconds())
	res, err := tx.ExecContext(ctx, query)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) ResetSyncClock(ctx context.Context, tx *bun.Tx, recordName string) (int64, error) {
	query := fmt.Sprintf("UPDATE %s SET sync_clock = ? WHERE name = ?;", ElectionTableName)
	res, err := tx.ExecContext(ctx, query, "now()", recordName)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (p *PostgreSqlService) GetMaster(ctx context.Context, tx *bun.Tx) (*MasterMetadata, error) {
	var res MasterMetadata
	err := tx.NewSelect().Model(&res).OrderExpr("id ASC").Limit(1).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (p *PostgreSqlService) Count(ctx context.Context, tx *bun.Tx) (int, error) {
	n, err := tx.NewSelect().Model(&MasterMetadata{}).Count(ctx)
	return int(n), err
}

func (p *PostgreSqlService) Conn() (*bun.Conn, error) {
	ctx, cancel := newDBContext()
	defer cancel()
	return p.dbProvider.GetConn(ctx)
}

func (p *PostgreSqlService) WithTx(f func(ctx context.Context, tx *bun.Tx) error) error {
	ctx, cancel := newDBContext()
	defer cancel()

	cnn, err := p.dbProvider.GetConn(ctx)
	if err != nil {
		return err
	}
	defer cnn.Close()

	tx, err := cnn.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// The parent connection cannot close on ErrBadConn until this transaction ends.
	if err := f(ctx, &tx); err != nil {
		return err
	}
	return tx.Commit()
}
