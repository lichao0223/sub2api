package workinsight

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func withCleanupLimits(batch, budget time.Duration) func() {
	previousBatch, previousBudget := cleanupBatchTimeout, cleanupRunBudget
	cleanupBatchTimeout, cleanupRunBudget = batch, budget
	return func() {
		cleanupBatchTimeout, cleanupRunBudget = previousBatch, previousBudget
	}
}

func TestCleanupScheduleRunsDailyAndAfterPendingRun(t *testing.T) {
	location, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 12, day, hour, minute, 0, 0, location)
	}
	var schedule cleanupSchedule
	require.False(t, schedule.due(at(24, 3, 29), "03:30"))
	require.True(t, schedule.due(at(24, 3, 30), "03:30"))
	require.False(t, schedule.due(at(24, 3, 30), "03:30"))
	require.False(t, schedule.due(at(24, 3, 31), "03:30"))

	// Budget spent with rows still expired: due again after cleanupRetryInterval.
	schedule.nextRetry = at(24, 3, 40)
	require.False(t, schedule.due(at(24, 3, 39), "03:30"))
	require.True(t, schedule.due(at(24, 3, 40), "03:30"))
	require.False(t, schedule.due(at(24, 3, 41), "03:30"))

	// A finished run leaves nothing pending until the next day.
	require.False(t, schedule.due(at(24, 12, 0), "03:30"))
	require.True(t, schedule.due(at(25, 3, 30), "03:30"))
}

func TestRunCleanupReportsSlowBatchAndRequestsRetry(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(withCleanupLimits(20*time.Millisecond, time.Second))
	cfg := storedConfig{Config: DefaultConfig()}

	// The batch deadline expires on the first statement: the transaction is
	// rolled back and the run reports the failure, keeping expired rows for
	// the retry tick.
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ai_work_insight_samples WHERE id = ANY\(ARRAY\(SELECT id FROM ai_work_insight_samples`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillDelayFor(500 * time.Millisecond).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ops := &heartbeatOps{}
	service := &Service{repo: NewRepository(db), ops: ops}
	pending := service.runCleanup(context.Background(), time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC), cfg)

	require.True(t, pending)
	require.Len(t, ops.inputs, 1)
	require.Equal(t, jobCleanup+"_failed", *ops.inputs[0].LastError)
	// The rollback of a cancelled transaction is issued asynchronously by
	// database/sql once the context is done, so wait for it.
	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, time.Second, time.Millisecond)
}

func TestRunCleanupMarksPendingWhenBudgetExpiresMidBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(withCleanupLimits(5*time.Second, 30*time.Millisecond))
	cfg := storedConfig{Config: DefaultConfig()}

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ai_work_insight_samples WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`DELETE FROM ai_work_insight_batches WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillDelayFor(500 * time.Millisecond).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ops := &heartbeatOps{}
	service := &Service{repo: NewRepository(db), ops: ops}
	pending := service.runCleanup(context.Background(), time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC), cfg)

	// The budget running out is a partial run, not a failure: the heartbeat
	// records what was done plus pending=true so the retry tick continues.
	require.True(t, pending)
	require.Len(t, ops.inputs, 1)
	require.Nil(t, ops.inputs[0].LastError)
	require.NotNil(t, ops.inputs[0].LastSuccessAt)
	require.Equal(t, "samples=0 batches=0 daily=0 pending=true", *ops.inputs[0].LastResult)
	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, time.Second, time.Millisecond)
}

func TestRunCleanupDrainsExpiredRowsAcrossBatches(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(withCleanupLimits(time.Second, 5*time.Second))
	cfg := storedConfig{Config: DefaultConfig()}

	// First batch fills the limit on batches, so a second batch is due.
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ai_work_insight_samples WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ai_work_insight_batches WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, int64(cfg.CleanupBatchSize)))
	mock.ExpectExec(`DELETE FROM ai_user_daily_work_insights WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	// Second batch is below the limit on every table: the run is done.
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ai_work_insight_samples WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ai_work_insight_batches WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 10))
	mock.ExpectExec(`DELETE FROM ai_user_daily_work_insights WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	ops := &heartbeatOps{}
	service := &Service{repo: NewRepository(db), ops: ops}
	pending := service.runCleanup(context.Background(), time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC), cfg)

	require.False(t, pending)
	require.Len(t, ops.inputs, 1)
	require.Nil(t, ops.inputs[0].LastError)
	require.Equal(t, "samples=0 batches=5010 daily=0", *ops.inputs[0].LastResult)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCleanupReportsNoRowsWhenTransactionRollsBack(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := DefaultConfig()
	now := time.Date(2026, 12, 24, 3, 30, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM ai_work_insight_samples WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 5))
	mock.ExpectExec(`DELETE FROM ai_work_insight_batches WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnResult(sqlmock.NewResult(0, 5))
	mock.ExpectExec(`DELETE FROM ai_user_daily_work_insights WHERE id = ANY\(ARRAY\(`).
		WithArgs(sqlmock.AnyArg(), cfg.CleanupBatchSize).
		WillReturnError(errors.New("statement timeout"))
	mock.ExpectRollback()

	result, err := NewRepository(db).Cleanup(context.Background(), now, cfg)
	require.Error(t, err)
	// The failed transaction rolled back the earlier deletes, so nothing may
	// be reported as deleted.
	require.Equal(t, CleanupResult{}, result)
	require.NoError(t, mock.ExpectationsWereMet())
}
