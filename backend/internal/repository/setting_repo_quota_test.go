//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// newMockSettingRepo 创建基于 PostgreSQL 方言与 sqlmock 的 settingRepository，
// 用于真实覆盖 Ent 在 PostgreSQL 下执行 ON CONFLICT DO NOTHING RETURNING id 的行为。
func newMockSettingRepo(t *testing.T) (*settingRepository, sqlmock.Sqlmock, *ent.Client) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	drv := entsql.OpenDB(dialect.Postgres, db)
	client := ent.NewClient(ent.Driver(drv))
	return NewSettingRepository(client).(*settingRepository), mock, client
}

func TestConsumeRegistrationQuota_ExistingRowConflictNoRows(t *testing.T) {
	repo, mock, _ := newMockSettingRepo(t)
	now := time.Now()

	mock.ExpectBegin()
	// PostgreSQL 下记录已存在时 ON CONFLICT DO NOTHING RETURNING id 返回空结果集，Ent 返回 sql.ErrNoRows。
	mock.ExpectQuery(`INSERT INTO "settings".*ON CONFLICT \("key"\) DO NOTHING RETURNING "id"`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota, "3", sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT "settings"\."id", "settings"\."key", "settings"\."value", "settings"\."updated_at" FROM "settings" WHERE "settings"\."key" = \$1 LIMIT 2 FOR UPDATE`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(7), service.SettingKeyRegistrationRemainingQuota, "2", now))
	mock.ExpectExec(`UPDATE "settings" SET "value" = \$1, "updated_at" = \$2 WHERE "id" = \$3`).
		WithArgs("1", sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id", "key", "value", "updated_at" FROM "settings" WHERE "id" = \$1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(7), service.SettingKeyRegistrationRemainingQuota, "1", now))
	mock.ExpectCommit()

	consumed, err := repo.ConsumeRegistrationQuota(context.Background())
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestConsumeRegistrationQuota_FirstInsert(t *testing.T) {
	repo, mock, _ := newMockSettingRepo(t)
	now := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO "settings".*ON CONFLICT \("key"\) DO NOTHING RETURNING "id"`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota, "3", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectQuery(`SELECT "settings"\."id", "settings"\."key", "settings"\."value", "settings"\."updated_at" FROM "settings" WHERE "settings"\."key" = \$1 LIMIT 2 FOR UPDATE`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(1), service.SettingKeyRegistrationRemainingQuota, "3", now))
	mock.ExpectExec(`UPDATE "settings" SET "value" = \$1, "updated_at" = \$2 WHERE "id" = \$3`).
		WithArgs("2", sqlmock.AnyArg(), int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id", "key", "value", "updated_at" FROM "settings" WHERE "id" = \$1`).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(1), service.SettingKeyRegistrationRemainingQuota, "2", now))
	mock.ExpectCommit()

	consumed, err := repo.ConsumeRegistrationQuota(context.Background())
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestConsumeRegistrationQuota_ZeroRemaining(t *testing.T) {
	repo, mock, _ := newMockSettingRepo(t)
	now := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO "settings".*ON CONFLICT \("key"\) DO NOTHING RETURNING "id"`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota, "3", sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT "settings"\."id", "settings"\."key", "settings"\."value", "settings"\."updated_at" FROM "settings" WHERE "settings"\."key" = \$1 LIMIT 2 FOR UPDATE`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(7), service.SettingKeyRegistrationRemainingQuota, "0", now))
	mock.ExpectRollback()

	consumed, err := repo.ConsumeRegistrationQuota(context.Background())
	require.NoError(t, err)
	require.False(t, consumed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestConsumeRegistrationQuota_ReuseExternalTx(t *testing.T) {
	repo, mock, client := newMockSettingRepo(t)
	now := time.Now()

	mock.ExpectBegin()
	tx, err := client.Tx(context.Background())
	require.NoError(t, err)
	execCtx := ent.NewTxContext(context.Background(), tx)

	mock.ExpectQuery(`INSERT INTO "settings".*ON CONFLICT \("key"\) DO NOTHING RETURNING "id"`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota, "3", sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT "settings"\."id", "settings"\."key", "settings"\."value", "settings"\."updated_at" FROM "settings" WHERE "settings"\."key" = \$1 LIMIT 2 FOR UPDATE`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(7), service.SettingKeyRegistrationRemainingQuota, "2", now))
	mock.ExpectExec(`UPDATE "settings" SET "value" = \$1, "updated_at" = \$2 WHERE "id" = \$3`).
		WithArgs("1", sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id", "key", "value", "updated_at" FROM "settings" WHERE "id" = \$1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(int64(7), service.SettingKeyRegistrationRemainingQuota, "1", now))
	mock.ExpectCommit()

	consumed, err := repo.ConsumeRegistrationQuota(execCtx)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, tx.Commit())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestConsumeRegistrationQuota_RealDBErrorPropagated(t *testing.T) {
	repo, mock, _ := newMockSettingRepo(t)
	dbErr := errors.New("connection reset by peer")

	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO "settings".*ON CONFLICT \("key"\) DO NOTHING RETURNING "id"`).
		WithArgs(service.SettingKeyRegistrationRemainingQuota, "3", sqlmock.AnyArg()).
		WillReturnError(dbErr)
	mock.ExpectRollback()

	consumed, err := repo.ConsumeRegistrationQuota(context.Background())
	require.ErrorIs(t, err, dbErr)
	require.False(t, consumed)
	require.NoError(t, mock.ExpectationsWereMet())
}
