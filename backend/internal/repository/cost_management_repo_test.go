package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestGetCostRequestDetails(t *testing.T) {
	for _, empty := range []bool{false, true} {
		name := "with requests"
		if empty {
			name = "empty range"
		}
		t.Run(name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			start := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
			end := start.AddDate(0, 0, 1)
			rows := sqlmock.NewRows([]string{
				"id", "created_at", "request_id", "model", "upstream_model",
				"input_tokens", "cache_creation_tokens", "cache_read_tokens", "output_tokens", "image_input_tokens", "image_output_tokens",
				"billing_mode", "input_cost", "cache_write_cost", "cache_read_cost", "output_cost", "image_input_cost", "image_output_cost",
				"per_request_cost", "time_multiplier", "total_cost", "total_count", "total_account_cost",
			})
			if !empty {
				rows.AddRow(1, start, "req-1", "client-model", "upstream-model",
					1_000_000, 0, 0, 1_000_000, 0, 0, "token", 1, 0, 0, 2, 0, 0, 0, 1, 3, 1, 3)
			}
			// Every computed CTE column referenced by the outer query needs a name.
			mock.ExpectQuery(`(?s)WITH scoped AS .* AS request_id,.* AS model,.* AS upstream_model,.* AS image_input_tokens,.* AS image_output_tokens,.* AS cost_mode.*FROM scoped`).
				WithArgs(int64(7), start, end).WillReturnRows(rows)

			details, err := (&costManagementRepository{db: db}).GetCostRequestDetails(context.Background(), 7, start, end)
			require.NoError(t, err)
			require.NotNil(t, details.Items)
			if empty {
				require.Empty(t, details.Items)
				require.Zero(t, details.TotalCount)
				require.Zero(t, details.TotalAccountCost)
			} else {
				require.Len(t, details.Items, 1)
				require.EqualValues(t, 1, details.TotalCount)
				require.Equal(t, "req-1", details.Items[0].RequestID)
				require.Equal(t, "client-model", details.Items[0].Model)
				require.Equal(t, "upstream-model", details.Items[0].UpstreamModel)
				require.Equal(t, float64(3), details.Items[0].TotalCostCNY)
				require.Equal(t, float64(3), details.TotalAccountCost)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestFixedBillingPeriodPreservesOriginalAnchor(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	anchor := time.Date(2026, time.January, 31, 0, 0, 0, 0, loc)

	start, end := fixedBillingPeriod(time.Date(2026, time.February, 15, 0, 0, 0, 0, loc), anchor)
	require.Equal(t, "2026-01-31", start.Format("2006-01-02"))
	require.Equal(t, "2026-02-28", end.Format("2006-01-02"))

	start, end = fixedBillingPeriod(time.Date(2026, time.March, 15, 0, 0, 0, 0, loc), anchor)
	require.Equal(t, "2026-02-28", start.Format("2006-01-02"))
	require.Equal(t, "2026-03-31", end.Format("2006-01-02"))
}

func TestFixedBillingPeriodUsesCostTimezoneForDatabaseTimestamps(t *testing.T) {
	day := time.Date(2026, time.July, 29, 0, 0, 0, 0, time.UTC)
	anchor := time.Date(2026, time.June, 30, 16, 0, 0, 0, time.UTC)
	start, end := fixedBillingPeriod(day, anchor)
	require.Equal(t, "2026-07-01", start.Format("2006-01-02"))
	require.Equal(t, "2026-08-01", end.Format("2006-01-02"))
}

func TestCostAnalysisRangeUsesExactBucketCounts(t *testing.T) {
	now := time.Date(2026, time.July, 29, 12, 0, 0, 0, time.UTC)
	start, grain := costAnalysisRange("month", now)
	require.Equal(t, "2025-08-01", start.Format("2006-01-02"))
	require.Equal(t, "month", grain)
	start, grain = costAnalysisRange("year", now)
	require.Equal(t, "2022-01-01", start.Format("2006-01-02"))
	require.Equal(t, "year", grain)
}

func TestListCostPriceHistoryIncludesCacheReadAndTimePricing(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	effective := time.Date(2026, 8, 28, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("SELECT v.id,v.plan_id").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{
		"id", "plan_id", "unit_id", "unit_name", "version", "effective_from", "effective_to", "cycle", "fixed", "monthly",
	}).AddRow(11, 7, nil, "", 1, effective, nil, "", "0", "0"))
	mock.ExpectQuery("SELECT mp.plan_version_id").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{
		"version_id", "model", "mode", "input", "output", "cache_write", "cache_read", "image_input", "image_output", "request", "time_pricing",
	}).AddRow(11, "deepseek-v4-flash", "token", "1.5", "4.5", "1.5", "0.05", "0", "0", "0", `{"timezone":"Asia/Shanghai","weekdays_only":true,"periods":[{"start_time":"09:00:00","end_time":"12:00:00","multiplier":2}]}`))

	history, err := (&costManagementRepository{db: db}).ListCostPriceHistory(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, "0.05", history[0].Prices[0].CacheReadPriceCNY)
	require.True(t, history[0].Prices[0].TimePricing.WeekdaysOnly)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRebuildUsageRangeHonorsWeekdaysOnlyTimePricing(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	start := time.Date(2026, 8, 28, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	mock.ExpectExec("weekdays_only.*EXTRACT\\(ISODOW").WithArgs(start, end).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, rebuildUsageRange(context.Background(), tx, start, end))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPreviousCostRangePreservesWholeMonths(t *testing.T) {
	start := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	previousStart, previousEnd := previousCostRange(start, end)
	require.Equal(t, "2026-01-01", previousStart.Format("2006-01-02"))
	require.Equal(t, "2026-02-01", previousEnd.Format("2006-01-02"))
}

func TestNormalizeFixedCostConvertsYearlyToMonthly(t *testing.T) {
	cycle, unit, monthly, err := normalizeFixedCost("yearly", "1200", "")
	require.NoError(t, err)
	require.Equal(t, "yearly", cycle)
	require.Equal(t, "1200", unit)
	require.Equal(t, "100", monthly)
}

func TestNormalizeCostAmountRemovesDatabaseScale(t *testing.T) {
	require.Equal(t, "4500", normalizeCostAmount("4500.000000000000"))
	require.Equal(t, "1.25", normalizeCostAmount("1.250000000000"))
}

func TestUpdateCostPlanOnlyChangesBasicInformation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	effective := time.Date(2026, 1, 1, 10, 12, 0, 0, time.UTC)
	mock.ExpectExec("UPDATE cost_plans").WithArgs(int64(3), "GLM MAX 订阅", "coding_plan", "备注").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT p.name,p.plan_type").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{
			"name", "plan_type", "fixed_category", "status", "note", "version_id", "version_no",
			"effective_from", "effective_to", "billing_cycle", "fixed_unit_cost_cny",
			"monthly_unit_cost_cny", "subscription_unit_count", "account_count",
		}).AddRow("GLM MAX 订阅", "fixed", "coding_plan", "active", "备注", 21, 1, effective, nil, "yearly", "4500.000000000000", "375.000000000000", 0, 0))
	mock.ExpectQuery("SELECT upstream_model").
		WithArgs(int64(21)).
		WillReturnRows(sqlmock.NewRows([]string{
			"upstream_model", "billing_mode", "input_price_cny", "output_price_cny",
			"cache_write_price_cny", "cache_read_price_cny", "image_input_price_cny",
			"image_output_price_cny", "per_request_price_cny",
		}))

	plan, err := (&costManagementRepository{db: db}).UpdateCostPlan(context.Background(), 3, service.CostPlanBasicInput{
		Name: "GLM MAX 订阅", FixedCategory: "coding_plan", Note: "备注",
	})
	require.NoError(t, err)
	require.Equal(t, effective, plan.EffectiveFrom)
	require.Equal(t, "4500", plan.FixedUnitCostCNY)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAppendSubscriptionUnitPriceCreatesVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	current := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	next := current.AddDate(0, 1, 0)
	mock.ExpectQuery("SELECT effective_from,effective_to FROM cost_subscription_units").WithArgs(int64(9), int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"effective_from", "effective_to"}).AddRow(current, nil))
	mock.ExpectQuery("SELECT id,version_no,effective_from FROM cost_subscription_unit_versions").WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "version_no", "effective_from"}).AddRow(17, 1, current))
	mock.ExpectExec("UPDATE cost_subscription_unit_versions").WithArgs(int64(17), next).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO cost_subscription_unit_versions").WithArgs(int64(9), 2, next, "monthly", "160", "160").WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, appendSubscriptionUnitVersionTx(context.Background(), tx, 3, 9, next, "monthly", "160"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMeteredPriceChangeCreatesNewPlanVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	current := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	next := current.AddDate(0, 1, 0)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT plan_type,status FROM cost_plans").WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"plan_type", "status"}).AddRow("metered", "active"))
	mock.ExpectQuery("SELECT id,version_no,effective_from FROM cost_plan_versions").WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "version_no", "effective_from"}).AddRow(17, 1, current))
	mock.ExpectExec("UPDATE cost_plan_versions SET effective_to").WithArgs(int64(17), next).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO cost_plan_versions").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(18))
	mock.ExpectExec("INSERT INTO cost_model_prices").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO cost_jobs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = (&costManagementRepository{db: db}).ChangeCostPlanPrice(context.Background(), 3, service.CostPriceChangeInput{
		EffectiveFrom: next,
		Prices: []service.CostModelPrice{{
			UpstreamModel: "qwen3", BillingMode: "token", InputPriceCNY: "1", OutputPriceCNY: "2",
		}},
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFixedDefaultPriceChangeDoesNotQueueRecalculation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	current := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	next := current.AddDate(0, 1, 0)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT plan_type,status FROM cost_plans").WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"plan_type", "status"}).AddRow("fixed", "active"))
	mock.ExpectQuery("SELECT id,version_no,effective_from FROM cost_plan_versions").WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "version_no", "effective_from"}).AddRow(17, 1, current))
	mock.ExpectExec("UPDATE cost_plan_versions SET effective_to").WithArgs(int64(17), next).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO cost_plan_versions").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(18))
	mock.ExpectCommit()

	err = (&costManagementRepository{db: db}).ChangeCostPlanPrice(context.Background(), 3, service.CostPriceChangeInput{
		EffectiveFrom: next, UpdateDefault: true, BillingCycle: "monthly", FixedUnitCostCNY: "160",
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInsertFixedCostPlanIgnoresModelPrices(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	mock.ExpectQuery("INSERT INTO cost_plan_versions").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))

	err = (&costManagementRepository{db: db}).insertCostPlanVersion(
		context.Background(), tx, 1, 1,
		service.CostPlanInput{
			PlanType:         "fixed",
			BillingCycle:     "yearly",
			FixedUnitCostCNY: "4500",
			Prices:           []service.CostModelPrice{{}},
		},
	)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrepareSubscriptionUnitCreatesOnePurchasedInstance(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	planID := int64(8)
	effective := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery("INSERT INTO cost_subscription_units").
		WithArgs(planID, "ChatGPT Plus #3", effective).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(29))
	mock.ExpectQuery("SELECT billing_cycle,fixed_unit_cost_cny").WithArgs(planID, effective).
		WillReturnRows(sqlmock.NewRows([]string{"billing_cycle", "fixed_unit_cost_cny"}).AddRow("monthly", "140"))
	mock.ExpectExec("INSERT INTO cost_subscription_unit_versions").WithArgs(int64(29), 1, effective, "monthly", "140", "140").WillReturnResult(sqlmock.NewResult(1, 1))

	input := service.AccountCostInput{
		CostMode: "fixed", PlanID: &planID, EffectiveFrom: effective,
		NewSubscriptionUnitName: " ChatGPT Plus #3 ",
	}
	require.NoError(t, prepareSubscriptionUnitTx(context.Background(), tx, &input))
	require.Equal(t, int64(29), *input.SubscriptionUnitID)
	require.Empty(t, input.NewSubscriptionUnitName)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestEndCostSubscriptionUnitEndsCurrentAccountBindings(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 29, 10, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT effective_from,effective_to").
		WithArgs(int64(31)).
		WillReturnRows(sqlmock.NewRows([]string{"effective_from", "effective_to"}).AddRow(start, nil))
	mock.ExpectQuery("SELECT EXISTS").
		WithArgs(int64(31), end).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec("UPDATE cost_subscription_units").
		WithArgs(int64(31), end).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE cost_subscription_unit_versions").
		WithArgs(int64(31), end).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE account_cost_configs").
		WithArgs(int64(31), end).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO cost_jobs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, (&costManagementRepository{db: db}).EndCostSubscriptionUnit(context.Background(), 31, end))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveAccountCostCorrectsOnlyExistingConfigurationStartTime(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	accountID, planID, unitID := int64(7), int64(11), int64(31)
	original := time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC)
	corrected := time.Date(2026, 1, 29, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("SELECT id,effective_from").WithArgs(accountID, corrected).
		WillReturnRows(sqlmock.NewRows([]string{"id", "effective_from", "count", "cost_mode", "plan_id", "subscription_unit_id", "effective_to"}).
			AddRow(41, original, 1, "fixed", planID, unitID, nil))
	mock.ExpectQuery("SELECT plan_type,status").WithArgs(planID).
		WillReturnRows(sqlmock.NewRows([]string{"plan_type", "status"}).AddRow("fixed", "active"))
	mock.ExpectQuery("SELECT plan_id,effective_from,effective_to").WithArgs(unitID).
		WillReturnRows(sqlmock.NewRows([]string{"plan_id", "effective_from", "effective_to"}).AddRow(planID, corrected, nil))
	mock.ExpectExec("UPDATE account_cost_configs SET cost_mode").
		WithArgs(int64(41), "fixed", &planID, &unitID, corrected, nil, "", "").
		WillReturnResult(sqlmock.NewResult(0, 1))

	changed, err := saveAccountCostTx(context.Background(), tx, service.AccountCostInput{
		AccountID: accountID, CostMode: "fixed", PlanID: &planID, SubscriptionUnitID: &unitID, EffectiveFrom: corrected,
	})
	require.NoError(t, err)
	require.True(t, changed)
	mock.ExpectRollback()
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSaveAccountCostSkipsRecalculationWhenCostConfigIsUnchanged(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	accountID, planID, unitID := int64(7), int64(11), int64(31)
	effective := time.Date(2026, 1, 29, 0, 0, 0, 0, time.UTC)
	in := service.AccountCostInput{
		AccountID: accountID, CostMode: "fixed", PlanID: &planID, SubscriptionUnitID: &unitID, EffectiveFrom: effective,
	}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,effective_from").WithArgs(accountID, effective).
		WillReturnRows(sqlmock.NewRows([]string{"id", "effective_from", "count", "cost_mode", "plan_id", "subscription_unit_id", "effective_to"}).
			AddRow(41, effective, 1, "fixed", planID, unitID, nil))
	mock.ExpectQuery("SELECT plan_type,status").WithArgs(planID).
		WillReturnRows(sqlmock.NewRows([]string{"plan_type", "status"}).AddRow("fixed", "active"))
	mock.ExpectQuery("SELECT plan_id,effective_from,effective_to").WithArgs(unitID).
		WillReturnRows(sqlmock.NewRows([]string{"plan_id", "effective_from", "effective_to"}).AddRow(planID, effective, nil))
	mock.ExpectExec("UPDATE account_cost_configs SET cost_mode").
		WithArgs(int64(41), "fixed", &planID, &unitID, effective, nil, "", "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, (&costManagementRepository{db: db}).SaveAccountCost(context.Background(), in))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListAccountCostsUsesTheOverviewDateRangeForPendingCounts(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 30, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM accounts").WithArgs("", "").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("d.bucket_date>=\\$3::date AND d.bucket_date<\\$4::date").
		WithArgs("", "", start, end, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status", "cost_mode", "plan_id", "plan_name", "subscription_unit_id", "subscription_unit_name", "effective_from", "effective_to", "exclude_reason", "pending_count"}).
			AddRow(7, "GPT", "openai", "active", "fixed", 11, "GPT 订阅", 31, "订阅 #1", start, nil, "", 9))

	items, total, err := (&costManagementRepository{db: db}).ListAccountCosts(context.Background(), 1, 20, "", "", start, end)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, int64(9), items[0].PendingCount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCostOverviewPendingCountExcludesDeletedAccounts(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("SUM\\(pending_count\\) FILTER\\(WHERE calculation_status='pending' AND EXISTS\\(SELECT 1 FROM accounts a WHERE a.id=cost_daily_aggregates.account_id AND a.deleted_at IS NULL\\)\\)").
		WillReturnRows(sqlmock.NewRows([]string{"dynamic", "fixed", "total", "pending", "errors", "eligible", "calculated"}).AddRow("0", "0", "0", 1445, 0, 3651, 0))
	mock.ExpectQuery("SELECT j.last_success_at").WillReturnRows(sqlmock.NewRows([]string{"last_success_at", "status", "error_message", "backlog"}).AddRow(nil, "succeeded", "", int64(0)))
	mock.ExpectQuery("SELECT COALESCE\\(SUM\\(amount_cny\\)").WillReturnRows(sqlmock.NewRows([]string{"previous_total"}).AddRow("0"))
	mock.ExpectQuery("SELECT MIN\\(ul.created_at\\),MAX\\(ul.created_at\\)").WillReturnRows(sqlmock.NewRows([]string{"min", "max", "exists"}).AddRow(nil, nil, false))

	overview, err := (&costManagementRepository{db: db}).GetCostOverview(context.Background(), time.Now().AddDate(0, 0, -1), time.Now())
	require.NoError(t, err)
	require.Equal(t, int64(1445), overview.PendingCount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFixedDailyCostProjectsEffectivePartOfMonth(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)
	monthStart := time.Date(2026, time.August, 1, 0, 0, 0, 0, loc)
	effectiveFrom := time.Date(2026, time.August, 16, 0, 0, 0, 0, loc)
	total := decimal.Zero
	for day := monthStart; day.Before(monthStart.AddDate(0, 1, 0)); day = day.AddDate(0, 0, 1) {
		total = total.Add(fixedDailyCost(day, decimal.NewFromInt(310), monthStart, sql.NullTime{}, effectiveFrom, sql.NullTime{}))
	}
	require.True(t, total.Equal(decimal.NewFromInt(160)), total.String())
}

func TestCostOverviewEstimatesFullCurrentMonthFixedCost(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	today := time.Now().In(loc)
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
	monthEnd := monthStart.AddDate(0, 1, 0)

	mock.ExpectQuery("SELECT COALESCE\\(SUM\\(amount_cny\\)").
		WithArgs(monthStart, today.AddDate(0, 0, 1)).
		WillReturnRows(sqlmock.NewRows([]string{"dynamic", "fixed", "total", "pending", "errors", "eligible", "calculated"}).AddRow("100", "10", "110", 0, 0, 1, 1))
	mock.ExpectQuery("SELECT j.last_success_at").WillReturnRows(sqlmock.NewRows([]string{"last_success_at", "status", "error_message", "backlog"}).AddRow(nil, "succeeded", "", int64(0)))
	mock.ExpectQuery("SELECT COALESCE\\(SUM\\(amount_cny\\)").WillReturnRows(sqlmock.NewRows([]string{"previous_total"}).AddRow("0"))
	mock.ExpectQuery("SELECT MIN\\(ul.created_at\\),MAX\\(ul.created_at\\)").WillReturnRows(sqlmock.NewRows([]string{"min", "max", "exists"}).AddRow(nil, nil, false))
	mock.ExpectQuery("SELECT v.monthly_unit_cost_cny").
		WithArgs(monthStart, monthEnd).
		WillReturnRows(sqlmock.NewRows([]string{"monthly", "unit_from", "unit_to", "version_from", "version_to"}).AddRow("310", monthStart, nil, monthStart, nil))

	overview, err := (&costManagementRepository{db: db}).GetCostOverview(context.Background(), monthStart, today.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.NotNil(t, overview.EstimatedTotalCostCNY)
	require.Equal(t, "410", *overview.EstimatedTotalCostCNY)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCostBreakdownMatchesSelectedScope(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("CASE d.aggregate_scope WHEN 'usage' THEN 'metered' ELSE 'fixed' END").
		WithArgs(start, end, "fixed").
		WillReturnRows(sqlmock.NewRows([]string{"mode", "plan", "account", "unit", "model", "billing_mode", "input_price", "output_price", "cache_write_price", "cache_read_price", "request_price", "billing_cycle", "fixed_cost", "monthly_cost", "requests", "input", "output", "cache_write", "cache_read", "amount", "total"}).
			AddRow("fixed", "Kimi 套餐 199", "", "Kimi 199", "", "", "0", "0", "0", "0", "0", "monthly", "375", "375", 0, 0, 0, 0, 0, "375", "375"))

	result, err := (&costManagementRepository{db: db}).GetCostBreakdown(context.Background(), start, end, "fixed")
	require.NoError(t, err)
	require.Equal(t, "375", result.TotalCostCNY)
	require.Equal(t, "Kimi 199", result.Items[0].SubscriptionUnitName)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPendingCostDetailsExposeReasonAndModel(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("SUM\\(SUM\\(d.pending_count\\)\\) OVER").
		WithArgs(start, end, int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "account", "start", "end", "issue", "model", "pending", "total"}).
			AddRow(7, "DeepSeek", start, start.AddDate(0, 0, 2), "missing_model_price", "deepseek-v4-pro", 12, 12))

	result, err := (&costManagementRepository{db: db}).GetPendingCostDetails(context.Background(), start, end, 7)
	require.NoError(t, err)
	require.Equal(t, int64(12), result.TotalCount)
	require.Equal(t, "missing_model_price", result.Items[0].IssueCode)
	require.Equal(t, "deepseek-v4-pro", result.Items[0].UpstreamModel)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateCostRecalculationRejectsOverlappingActiveJob(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectRollback()

	_, err = (&costManagementRepository{db: db}).CreateCostRecalculation(
		context.Background(),
		time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 29, 0, 0, 0, 0, time.UTC),
		1,
	)
	require.EqualError(t, err, "所选日期范围已有补算任务排队或运行中")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCancelCostRecalculation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectExec("UPDATE cost_jobs").
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, (&costManagementRepository{db: db}).CancelCostRecalculation(context.Background(), 7))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAutomaticCostRecalculationIncludesToday(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectBegin()
	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("(?s)SELECT 'recalculation','queued',start_date,\\(NOW\\(\\) AT TIME ZONE 'Asia/Shanghai'\\)::date,.*SELECT MIN\\(created_at\\) FROM usage_logs").
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, enqueueCostRecalculationTx(context.Background(), tx, time.Now().AddDate(0, -1, 0)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecalculationTimeoutIsRetried(t *testing.T) {
	status, retry := recalculationFailureStatus(context.DeadlineExceeded)
	require.Equal(t, "queued", status)
	require.True(t, retry)

	status, retry = recalculationFailureStatus(errors.New("invalid cost data"))
	require.Equal(t, "failed", status)
	require.False(t, retry)
}

func TestCostAnalysisEmptyCollectionsMarshalAsArrays(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("SELECT TO_CHAR").
		WillReturnRows(sqlmock.NewRows([]string{"bucket", "dynamic", "fixed", "total"}))
	mock.ExpectQuery("SELECT TO_CHAR").
		WillReturnRows(sqlmock.NewRows([]string{"bucket", "plan_id", "plan_name", "plan_type", "amount"}))
	mock.ExpectQuery("SELECT p.id").
		WillReturnRows(sqlmock.NewRows([]string{"plan_id", "plan_name", "amount", "total"}))

	analysis, err := (&costManagementRepository{db: db}).GetCostAnalysis(context.Background(), "day", time.Now())
	require.NoError(t, err)
	body, err := json.Marshal(analysis)
	require.NoError(t, err)
	require.JSONEq(t, `{"period":"day","total_cost_cny":"0","trend":[],"top":[]}`, string(body))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestCostAnalysisIncludesPlanBreakdownByBucket(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery("SELECT TO_CHAR").WillReturnRows(sqlmock.NewRows([]string{"bucket", "dynamic", "fixed", "total"}).
		AddRow("2026-08-28", "710.014", "199", "909.014"))
	mock.ExpectQuery("SELECT TO_CHAR").WillReturnRows(sqlmock.NewRows([]string{"bucket", "plan_id", "plan_name", "plan_type", "amount", "tokens"}).
		AddRow("2026-08-28", 1, "阿里云", "metered", "600", "120000000").
		AddRow("2026-08-28", 2, "Kimi 套餐 199", "fixed", "199", "0"))
	mock.ExpectQuery("SELECT p.id").WillReturnRows(sqlmock.NewRows([]string{"plan_id", "plan_name", "amount", "total"}))

	analysis, err := (&costManagementRepository{db: db}).GetCostAnalysis(context.Background(), "day", time.Now())
	require.NoError(t, err)
	require.Equal(t, []service.CostPlanShare{
		{PlanID: 1, PlanName: "阿里云", PlanType: "metered", AmountCNY: "600", TokenCount: costPlanTestStringPtr("120000000")},
		{PlanID: 2, PlanName: "Kimi 套餐 199", PlanType: "fixed", AmountCNY: "199"},
	}, analysis.Trend[0].Plans)
	require.NoError(t, mock.ExpectationsWereMet())
}

func costPlanTestStringPtr(value string) *string { return &value }

func shanghaiDay(t *testing.T, offsetDays int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Now().In(loc).AddDate(0, 0, offsetDays)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
}

func TestFixedRebuildCycleRebuildsEachDayOncePerCycle(t *testing.T) {
	repo := &costManagementRepository{}

	first := service.WithCostAggregationCycle(context.Background())
	repo.enterFixedRebuildCycle(first)
	require.True(t, repo.claimFixedRebuildDay("2026-11-24"))
	require.False(t, repo.claimFixedRebuildDay("2026-11-24"), "same day must be rebuilt once per cycle")
	require.True(t, repo.claimFixedRebuildDay("2026-11-25"))

	second := service.WithCostAggregationCycle(context.Background())
	repo.enterFixedRebuildCycle(second)
	require.True(t, repo.claimFixedRebuildDay("2026-11-24"), "a new cycle rebuilds dirty days again")
}

func TestFixedRebuildWithoutCycleMarkerAlwaysRebuilds(t *testing.T) {
	repo := &costManagementRepository{}
	for i := 0; i < 2; i++ {
		repo.enterFixedRebuildCycle(context.Background())
		require.True(t, repo.claimFixedRebuildDay("2026-11-25"))
	}
}

func TestFixedDayNeedsRebuildWhenTodayHasNoFixedRows(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}
	day := shanghaiDay(t, 0)

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM cost_daily_aggregates").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	needs, err := repo.fixedDayNeedsRebuild(context.Background(), tx, day)
	require.NoError(t, err)
	require.True(t, needs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFixedDayNeedsRebuildWhenFixedConfigurationChanged(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db, fixedConfigHash: "old-fingerprint"}
	day := shanghaiDay(t, 0)

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM cost_daily_aggregates").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("MAX\\(updated_at\\)::text FROM cost_subscription_units").
		WillReturnRows(sqlmock.NewRows([]string{"units_updated", "unit_count", "version_count", "configs_updated"}).
			AddRow("2026-11-25 10:00:00+08", int64(15), int64(16), "2026-11-25 10:00:00+08"))

	needs, err := repo.fixedDayNeedsRebuild(context.Background(), tx, day)
	require.NoError(t, err)
	require.True(t, needs)
	require.Equal(t, "2026-11-25 10:00:00+08|15|16|2026-11-25 10:00:00+08", repo.fixedConfigHash)
	require.NoError(t, mock.ExpectationsWereMet())
}

// expectIncrementalBatch programs the queries of one RunCostIncremental call.
func expectIncrementalBatch(t *testing.T, mock sqlmock.Sqlmock, checkpoint, maxID int64, day time.Time, todayExists bool) {
	t.Helper()
	mock.ExpectBegin()
	mock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectQuery("SELECT last_usage_log_id FROM cost_jobs").WillReturnRows(sqlmock.NewRows([]string{"last"}).AddRow(checkpoint))
	mock.ExpectExec("UPDATE cost_jobs SET status='running'").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("WITH batch AS").WithArgs(checkpoint, 2000).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(maxID))
	mock.ExpectExec("UPDATE cost_jobs SET last_usage_log_id").WithArgs(maxID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT DISTINCT\\(created_at").WithArgs(checkpoint, maxID).
		WillReturnRows(sqlmock.NewRows([]string{"day"}).AddRow(day))
	mock.ExpectQuery("SELECT DISTINCT DATE_TRUNC").WithArgs(checkpoint, maxID).
		WillReturnRows(sqlmock.NewRows([]string{"month"}))
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM cost_daily_aggregates").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(todayExists))
	if todayExists {
		mock.ExpectQuery("MAX\\(updated_at\\)::text FROM cost_subscription_units").
			WillReturnRows(sqlmock.NewRows([]string{"units_updated", "unit_count", "version_count", "configs_updated"}).
				AddRow("same", int64(1), int64(1), "same"))
	}
}

func TestRunCostIncrementalAdvancesCheckpointAndRebuildsFixedDayOnce(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}
	day := shanghaiDay(t, 0)
	ctx := service.WithCostAggregationCycle(context.Background())

	// Batch 1: rebuilds the touched day once.
	expectIncrementalBatch(t, mock, 0, 100, day, true)
	mock.ExpectExec("DELETE FROM cost_daily_aggregates WHERE bucket_date").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("FROM cost_subscription_units u").
		WillReturnRows(sqlmock.NewRows([]string{"unit_id", "plan_id", "version_id", "monthly", "unit_from", "unit_to", "version_from", "version_to"}))
	mock.ExpectCommit()

	processed, err := repo.RunCostIncremental(ctx, 2000)
	require.NoError(t, err)
	require.True(t, processed)
	require.NoError(t, mock.ExpectationsWereMet())

	// Batch 2 in the same cycle touches the same day: no second rebuild.
	expectIncrementalBatch(t, mock, 100, 200, day, true)
	mock.ExpectCommit()

	processed, err = repo.RunCostIncremental(ctx, 2000)
	require.NoError(t, err)
	require.True(t, processed)
	require.NoError(t, mock.ExpectationsWereMet())

	// A new aggregation cycle rebuilds the dirty day again.
	nextCtx := service.WithCostAggregationCycle(context.Background())
	expectIncrementalBatch(t, mock, 200, 300, day, true)
	mock.ExpectExec("DELETE FROM cost_daily_aggregates WHERE bucket_date").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("FROM cost_subscription_units u").
		WillReturnRows(sqlmock.NewRows([]string{"unit_id", "plan_id", "version_id", "monthly", "unit_from", "unit_to", "version_from", "version_to"}))
	mock.ExpectCommit()

	processed, err = repo.RunCostIncremental(nextCtx, 2000)
	require.NoError(t, err)
	require.True(t, processed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunCostIncrementalSkipsUntouchedTodayWhenRowsExist(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}
	yesterday := shanghaiDay(t, -1)
	ctx := service.WithCostAggregationCycle(context.Background())

	// The batch only touches yesterday; today already has fixed rows.
	expectIncrementalBatch(t, mock, 0, 100, yesterday, true)
	mock.ExpectExec("DELETE FROM cost_daily_aggregates WHERE bucket_date").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("FROM cost_subscription_units u").
		WillReturnRows(sqlmock.NewRows([]string{"unit_id", "plan_id", "version_id", "monthly", "unit_from", "unit_to", "version_from", "version_to"}))
	mock.ExpectCommit()

	processed, err := repo.RunCostIncremental(ctx, 2000)
	require.NoError(t, err)
	require.True(t, processed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunCostIncrementalRebuildsTodayWhenFixedRowsAreMissing(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}
	yesterday := shanghaiDay(t, -1)
	ctx := service.WithCostAggregationCycle(context.Background())

	expectIncrementalBatch(t, mock, 0, 100, yesterday, false)
	for range []int{0, 1} {
		mock.ExpectExec("DELETE FROM cost_daily_aggregates WHERE bucket_date").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("FROM cost_subscription_units u").
			WillReturnRows(sqlmock.NewRows([]string{"unit_id", "plan_id", "version_id", "monthly", "unit_from", "unit_to", "version_from", "version_to"}))
	}
	mock.ExpectCommit()

	processed, err := repo.RunCostIncremental(ctx, 2000)
	require.NoError(t, err)
	require.True(t, processed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDisableCostPlanPassesIDToUpdate(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}

	// No active account cost configs or subscription units: the guard must let the update through.
	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM account_cost_configs").
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"in_use"}).AddRow(false))
	// Regression: the UPDATE referenced $1 but no argument was passed, so PostgreSQL
	// answered "pq: there is no parameter $1" and the plan could never be disabled.
	mock.ExpectExec("UPDATE cost_plans SET status='disabled'").
		WithArgs(int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.DisableCostPlan(context.Background(), 5))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDisableCostPlanRejectsPlanStillInUse(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &costManagementRepository{db: db}

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM account_cost_configs").
		WithArgs(int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"in_use"}).AddRow(true))

	err := repo.DisableCostPlan(context.Background(), 5)
	require.Error(t, err)
	require.Contains(t, err.Error(), "请先结束该方案下正在使用的账号成本和订阅实例")
	require.NoError(t, mock.ExpectationsWereMet())
}
