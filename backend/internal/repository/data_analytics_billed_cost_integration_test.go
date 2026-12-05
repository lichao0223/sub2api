//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// billedCostWarehouse opens an isolated schema wired to the shared test server
// so batches can commit across connections, exactly like the live worker.
func billedCostWarehouse(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	schema := fmt.Sprintf("analytics_billed_%d", time.Now().UnixNano())
	_, err := integrationDB.ExecContext(ctx, `CREATE SCHEMA `+schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = integrationDB.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`) })
	dsn, err := url.Parse(integrationPostgresDSN)
	require.NoError(t, err)
	query := dsn.Query()
	query.Set("search_path", schema)
	dsn.RawQuery = query.Encode()
	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	seedAnalyticsFixture(t, ctx, tx, false)
	_, err = tx.ExecContext(ctx, `CREATE TABLE users(id BIGINT PRIMARY KEY,username TEXT)`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	return db, schema
}

// settle drains the batch queue; today's live refresh stops the loop on its own.
func settle(t *testing.T, ctx context.Context, repo *dataAnalyticsRepository) {
	t.Helper()
	for i := 0; i < 20; i++ {
		more, err := repo.RunAnalyticsBatch(ctx)
		require.NoError(t, err)
		if !more {
			return
		}
	}
	t.Fatal("analytics batch queue did not settle")
}

func TestAnalyticsBilledCostUsesSnapshottedRateAndStaysConsistent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, _ := billedCostWarehouse(t)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Now().In(loc)
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	priorMonth := thisMonth.AddDate(0, -2, 0)
	priorDay := priorMonth.AddDate(0, 0, 4).Format("2006-01-02")
	liveMonth := thisMonth.AddDate(0, -1, 0)
	liveDay := liveMonth.AddDate(0, 0, 6).Format("2006-01-02")

	_, err := db.ExecContext(ctx, `
      INSERT INTO users VALUES(1,'alice'),(2,'bob');
      INSERT INTO analytics_assignments(user_id,person_id,name,org_ids,org_names,basis,effective_from)
        VALUES(1,'P1','Alice',ARRAY['D1'],ARRAY['测试部门'],'manual',NOW()-INTERVAL '400 days'),
              (2,'P2','Bob',ARRAY['D1'],ARRAY['测试部门'],'manual',NOW()-INTERVAL '400 days');
      INSERT INTO cost_plans VALUES(1,'采购方案');
      INSERT INTO cost_plan_versions VALUES(1,1,1,NOW()-INTERVAL '400 days',NULL);
      INSERT INTO cost_model_prices(id,plan_version_id,upstream_model,billing_mode,input_price_cny) VALUES(1,1,'model','token',1);
      INSERT INTO account_cost_configs VALUES(1,1,'metered',1,NULL,NOW()-INTERVAL '400 days',NULL);
      INSERT INTO settings VALUES('data_analytics.tasks_enabled','{"enabled":true,"version":1}',NOW())
        ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value;
      UPDATE analytics_runtime_state SET seeded=TRUE,directory_synced_at=NOW();
      INSERT INTO analytics_directory_versions(digest,data,effective_at,actor_id) VALUES('test','{}',NOW(),0);
      INSERT INTO analytics_bucket_state(day,computed_at,request_count,pending_count)
        VALUES((NOW() AT TIME ZONE 'Asia/Shanghai')::date-1,NOW(),0,0);`)
	require.NoError(t, err)

	// Rows carry more precision than float64 can hold, so an intermediate
	// conversion would show up as a mismatch in the assertions below.
	insertLogs := func(statements string) {
		_, err := db.ExecContext(ctx, `INSERT INTO usage_logs(id,user_id,account_id,model,created_at,input_tokens,actual_cost)`+statements)
		require.NoError(t, err)
	}
	insertLogs(`VALUES(1,1,1,'model',` + quoteDate(priorDay) + `+INTERVAL '1 hour',1000,0.100000000001),
		(2,2,1,'model',` + quoteDate(priorDay) + `+INTERVAL '2 hour',2000,0.200000000002)`)

	repo := &dataAnalyticsRepository{db: db}
	_, err = db.ExecContext(ctx, `INSERT INTO analytics_dirty_days(day) VALUES($1::date)
		ON CONFLICT(day) DO UPDATE SET reason='usage',attempts=0,retry_after=NULL`, priorDay)
	require.NoError(t, err)
	settle(t, ctx, repo)

	// The default snapshot is 7.2; each row is rounded to 12 decimals first.
	require.Equal(t, "2.160000000021", monthlyBilled(t, ctx, db, priorMonth))
	require.Equal(t, "2.160000000021", dailyBilled(t, ctx, db, priorDay))

	// A new rate must not move the already published month.
	_, err = db.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,'8',NOW())
		ON CONFLICT(key) DO UPDATE SET value='8',updated_at=NOW()`, service.SettingKeyTokenRankingUSDToCNYRate)
	require.NoError(t, err)
	insertLogs(`VALUES(3,1,1,'model',` + quoteDate(liveDay) + `+INTERVAL '1 hour',1000,0.100000000001),
		(4,2,1,'model',` + quoteDate(liveDay) + `+INTERVAL '2 hour',2000,0.200000000002)`)
	_, err = db.ExecContext(ctx, `INSERT INTO analytics_dirty_days(day) VALUES($1::date)
		ON CONFLICT(day) DO UPDATE SET reason='usage',attempts=0,retry_after=NULL,changed_at=NOW()`, liveDay)
	require.NoError(t, err)
	settle(t, ctx, repo)

	require.Equal(t, "2.160000000021", monthlyBilled(t, ctx, db, priorMonth), "published history must keep its own rate")
	require.Equal(t, "2.400000000024", monthlyBilled(t, ctx, db, liveMonth), "recomputed day must follow the configured rate")

	// The read path must not fall back to raw requests once the day exists.
	_, err = db.ExecContext(ctx, `ALTER TABLE usage_logs RENAME TO usage_logs_offline`)
	require.NoError(t, err)
	period, err := service.NewAnalyticsPeriod(liveMonth.Year(), "month", []int{int(liveMonth.Month())}, now)
	require.NoError(t, err)
	report, err := repo.AnalyticsReport(ctx, service.AnalyticsQuery{Period: period, PageSize: 100})
	require.NoError(t, err)
	require.Equal(t, "2.400000000024", report.Summary.BilledCostCNY)
	// Only level 1 carries each person exactly once; deeper levels intentionally
	// repeat the amount into every ancestor.
	level1 := decimal.Zero
	for _, department := range report.Departments {
		if department.Level == 1 {
			level1 = level1.Add(decimal.RequireFromString(department.BilledCostCNY))
		}
	}
	require.True(t, level1.Equal(decimal.RequireFromString("2.400000000024")), "level-1 department total must match the summary: %s", level1)
	people := decimal.Zero
	byUser := map[int64]decimal.Decimal{}
	for _, row := range report.People {
		value := decimal.RequireFromString(row.BilledCostCNY)
		people = people.Add(value)
		byUser[row.UserID] = value
	}
	require.True(t, people.Equal(decimal.RequireFromString("2.400000000024")), "people total must match the department total: %s", people)
	require.True(t, byUser[1].Equal(decimal.RequireFromString("0.800000000008")))
	require.True(t, byUser[2].Equal(decimal.RequireFromString("1.600000000016")))

	drawer, err := repo.AnalyticsReport(ctx, service.AnalyticsQuery{Period: period, UserID: 1, PageSize: 100})
	require.NoError(t, err)
	require.Len(t, drawer.PersonMonths, 12)
	var seen bool
	for _, month := range drawer.PersonMonths {
		if month.Month != liveMonth.Format("2006-01-02") {
			continue
		}
		seen = true
		require.Equal(t, "0.800000000008", month.BilledCostCNY, "drawer must show the same decimal amount as the people list")
	}
	require.True(t, seen)

	// The new amount is an independent field: it never feeds metered or cost.
	require.True(t, decimal.RequireFromString(report.Summary.Metered).Equal(decimal.RequireFromString("0.003")), "metered must stay the purchase cost: %s", report.Summary.Metered)
	require.Equal(t, report.Summary.Metered, report.Summary.Cost)
	require.Equal(t, "0", report.Summary.Fixed)
}

// quoteDate renders a date as a timestamptz expression that keeps the local day.
func quoteDate(day string) string {
	return `'` + day + `'::date AT TIME ZONE 'Asia/Shanghai'`
}

func dailyBilled(t *testing.T, ctx context.Context, db *sql.DB, day string) string {
	t.Helper()
	var total string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(SUM(billed_cost_cny),0)::text FROM analytics_daily WHERE day=$1::date`, day).Scan(&total))
	return decimal.RequireFromString(total).String()
}

func monthlyBilled(t *testing.T, ctx context.Context, db *sql.DB, month time.Time) string {
	t.Helper()
	var total string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(SUM(billed_cost_cny),0)::text FROM analytics_monthly
		WHERE day=$1::date AND generation=(SELECT MAX(generation) FROM analytics_publications WHERE month=$1::date)`, month.Format("2006-01-02")).Scan(&total))
	return decimal.RequireFromString(total).String()
}

// The batch pins the configured rate at most once, and never clears a good
// snapshot when the setting is unusable.
func TestAnalyticsExchangeRateSnapshotKeepsLastValidValue(t *testing.T) {
	tx, ctx := analyticsMigrationFixture(t, false)
	_, err := tx.ExecContext(ctx, `
      CREATE TABLE rate_updates(n INT);
      CREATE FUNCTION count_rate_update() RETURNS trigger LANGUAGE plpgsql AS $$
      BEGIN INSERT INTO rate_updates VALUES(1); RETURN NEW; END $$;
      CREATE TRIGGER rate_update AFTER UPDATE OF usd_to_cny_rate ON analytics_runtime_state
        FOR EACH ROW EXECUTE FUNCTION count_rate_update();`)
	require.NoError(t, err)
	writes := func() int {
		var n int
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rate_updates`).Scan(&n))
		return n
	}
	rate := func() string {
		var value string
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT usd_to_cny_rate::text FROM analytics_runtime_state WHERE id=1`).Scan(&value))
		return decimal.RequireFromString(value).String()
	}
	// No setting keeps the migration default untouched.
	require.NoError(t, snapshotAnalyticsExchangeRate(ctx, tx))
	require.Equal(t, "7.2", rate())
	require.Zero(t, writes())

	for _, invalid := range []string{"NaN", "Inf", "-Inf", "-7.2", "0", "abc", "1000000000000"} {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,$2,NOW())
			ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=NOW()`, service.SettingKeyTokenRankingUSDToCNYRate, invalid)
		require.NoError(t, err)
		require.NoError(t, snapshotAnalyticsExchangeRate(ctx, tx), invalid)
		require.Equal(t, "7.2", rate(), "invalid %s must keep the last valid snapshot", invalid)
	}

	_, err = tx.ExecContext(ctx, `UPDATE settings SET value='8.35' WHERE key=$1`, service.SettingKeyTokenRankingUSDToCNYRate)
	require.NoError(t, err)
	require.NoError(t, snapshotAnalyticsExchangeRate(ctx, tx))
	require.Equal(t, "8.35", rate())
	require.Equal(t, 1, writes())
	// Repeating within the same batch must not rewrite the row again.
	require.NoError(t, snapshotAnalyticsExchangeRate(ctx, tx))
	require.NoError(t, snapshotAnalyticsExchangeRate(ctx, tx))
	require.Equal(t, 1, writes(), "the snapshot is written once per rate change, not per day")
}

// The aggregation INSERT ... SELECT lists analyticsMeasures by name in the order
// analytics_resolve_log emits them, so a column added to analytics_daily without
// rebuilding the function would silently shift every amount one position.
func TestAnalyticsResolveLogMatchesDailyColumns(t *testing.T) {
	tx, ctx := analyticsMigrationFixture(t, false)
	var result string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT pg_get_function_result('analytics_resolve_log(usage_logs)'::regprocedure)`).Scan(&result))
	require.Equal(t, "SETOF analytics_daily", result,
		"the resolver must stay bound to the table so drift is reported by PostgreSQL")

	// Compare the emitted row shape with the table definition, positionally.
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_logs(id,user_id,account_id,model,created_at,input_tokens,actual_cost)
		VALUES(1,1,1,'model',NOW(),1000,0.1)`)
	require.NoError(t, err)
	rows, err := tx.QueryContext(ctx, `SELECT f.* FROM usage_logs ul CROSS JOIN LATERAL analytics_resolve_log(ul) f`)
	require.NoError(t, err)
	emitted, err := rows.Columns()
	require.NoError(t, err)
	require.NoError(t, rows.Close())

	defined, err := tx.QueryContext(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='analytics_daily' ORDER BY ordinal_position`)
	require.NoError(t, err)
	var columns []string
	for defined.Next() {
		var name string
		require.NoError(t, defined.Scan(&name))
		columns = append(columns, name)
	}
	require.NoError(t, defined.Err())
	require.NoError(t, defined.Close())
	require.Equal(t, columns, emitted, "the resolver must return the daily table's columns in table order")
	require.Len(t, emitted, 21)
	require.Equal(t, "billed_cost_cny", emitted[len(emitted)-1], "the new measure must be emitted last")

	// The three summary tables must all carry the weighted amount.
	for _, table := range []string{"analytics_daily", "analytics_archived_daily", "analytics_monthly"} {
		var dataType, isNullable string
		var scale, precision int
		require.NoError(t, tx.QueryRowContext(ctx, `SELECT data_type, is_nullable, numeric_scale, numeric_precision
			FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1
			  AND column_name='billed_cost_cny'`, table).Scan(&dataType, &isNullable, &scale, &precision))
		require.Equal(t, "numeric", dataType, table)
		require.Equal(t, "NO", isNullable, table)
		require.EqualValues(t, 12, scale, table)
		require.EqualValues(t, 20, precision, table)
	}
	var rateType string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT data_type FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='analytics_runtime_state' AND column_name='usd_to_cny_rate'`).Scan(&rateType))
	require.Equal(t, "numeric", rateType)

	// The resolver must price the row from actual_cost and the pinned rate.
	var billed string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT f.billed_cost_cny::text
		FROM usage_logs ul CROSS JOIN LATERAL analytics_resolve_log(ul) f WHERE ul.id=1`).Scan(&billed))
	require.Equal(t, "0.72", decimal.RequireFromString(billed).String(), "0.1 USD at the 7.2 default rate")
	var rate string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT usd_to_cny_rate::text FROM analytics_runtime_state WHERE id=1`).Scan(&rate))
	require.Equal(t, "7.2", decimal.RequireFromString(rate).String())
}

// Deleting raw requests folds their billed amount into the archived baseline;
// recomputing the day afterwards must reproduce the same total, not double it.
func TestAnalyticsArchiveKeepsBilledCostOncePerDay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, _ := billedCostWarehouse(t)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	// archived rows are only kept inside the 12-month daily window, so use a
	// day that is old enough for pruning but still within that window.
	day := time.Now().In(loc).AddDate(0, -2, 0)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	dayString := day.Format("2006-01-02")

	_, err := db.ExecContext(ctx, `
      INSERT INTO users VALUES(1,'alice');
      INSERT INTO analytics_assignments(user_id,person_id,name,org_ids,org_names,basis,effective_from)
        VALUES(1,'P1','Alice',ARRAY['D1'],ARRAY['测试部门'],'manual',NOW()-INTERVAL '400 days');
      INSERT INTO cost_plans VALUES(1,'采购方案');
      INSERT INTO cost_plan_versions VALUES(1,1,1,NOW()-INTERVAL '400 days',NULL);
      INSERT INTO cost_model_prices(id,plan_version_id,upstream_model,billing_mode,input_price_cny) VALUES(1,1,'model','token',1);
      INSERT INTO account_cost_configs VALUES(1,1,'metered',1,NULL,NOW()-INTERVAL '400 days',NULL);
      UPDATE analytics_runtime_state SET activated=TRUE,seeded=TRUE,directory_synced_at=NOW();
      INSERT INTO analytics_directory_versions(digest,data,effective_at,actor_id) VALUES('test','{}',NOW(),0);
      INSERT INTO usage_logs(id,user_id,account_id,model,created_at,input_tokens,actual_cost)
        VALUES(1,1,1,'model',`+quoteDate(dayString)+`+INTERVAL '1 hour',1000,0.100000000001),
              (2,1,1,'model',`+quoteDate(dayString)+`+INTERVAL '2 hour',2000,0.200000000002);`)
	require.NoError(t, err)

	repo := &dataAnalyticsRepository{db: db}
	// Account the day before anything is removed, exactly like the worker does.
	// Yesterday's bucket stops the catch-up queue from seeding unrelated days.
	_, err = db.ExecContext(ctx, `INSERT INTO analytics_bucket_state(day,computed_at,request_count,pending_count)
		VALUES((NOW() AT TIME ZONE 'Asia/Shanghai')::date-1,NOW(),0,0)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO analytics_dirty_days(day) VALUES($1::date)
		ON CONFLICT(day) DO UPDATE SET reason='usage',attempts=0,retry_after=NULL`, dayString)
	require.NoError(t, err)
	settle(t, ctx, repo)

	require.Equal(t, "2.160000000021", dailyBilled(t, ctx, db, dayString))

	// Retire the raw rows through the retention path so the statement-level
	// delete trigger folds them into analytics_archived_daily.
	cleanup := newDashboardAggregationRepositoryWithSQL(db)
	require.NoError(t, cleanup.cleanupUsageLogsBatches(ctx, day.AddDate(0, 0, 1)))
	var raw int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs`).Scan(&raw))
	require.Zero(t, raw, "the fixture rows must be retired")
	require.Equal(t, "2.160000000021", dailyBilled(t, ctx, db, dayString),
		"archiving must not change the day's amount")
	var archivedAmount, archivedCount string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(SUM(billed_cost_cny),0)::text
		FROM analytics_archived_daily WHERE day=$1::date`, dayString).Scan(&archivedAmount))
	require.Equal(t, "2.160000000021", decimal.RequireFromString(archivedAmount).String())
	require.NoError(t, db.QueryRowContext(ctx, `SELECT archived_count::text FROM analytics_bucket_state WHERE day=$1::date`, dayString).Scan(&archivedCount))
	require.Equal(t, "2", archivedCount)
	require.Equal(t, "7.2", snapshotRate(t, ctx, db))

	// Recomputing the day reads raw rows (none left) plus the archived baseline.
	// usage is the only reason that reaches that UNION: cost/directory/rebuild
	// stop earlier when the source rows are gone. The total must stay identical
	// instead of doubling or dropping to zero.
	for pass := 1; pass <= 2; pass++ {
		_, err = db.ExecContext(ctx, `INSERT INTO analytics_dirty_days(day,reason) VALUES($1::date,'usage')
			ON CONFLICT(day) DO UPDATE SET reason='usage',attempts=0,retry_after=NULL,changed_at=NOW()`, dayString)
		require.NoError(t, err)
		settle(t, ctx, repo)
		require.Equal(t, "2.160000000021", dailyBilled(t, ctx, db, dayString),
			"pass %d must not double the archived baseline", pass)
	}
	var blocked int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM analytics_dirty_days WHERE day=$1::date`, dayString).Scan(&blocked))
	require.Zero(t, blocked, "the queue must be drained")
}

func snapshotRate(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var rate string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT usd_to_cny_rate::text FROM analytics_runtime_state WHERE id=1`).Scan(&rate))
	return decimal.RequireFromString(rate).String()
}
