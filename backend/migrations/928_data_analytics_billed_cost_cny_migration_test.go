package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnalyticsBilledCostCNYMigration(t *testing.T) {
	content, err := FS.ReadFile("928_data_analytics_billed_cost_cny.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	for _, table := range []string{"analytics_daily", "analytics_archived_daily", "analytics_monthly"} {
		require.Contains(t, sql, "ALTER TABLE "+table+" ADD COLUMN IF NOT EXISTS billed_cost_cny NUMERIC(20,12) NOT NULL DEFAULT 0")
	}
	require.Contains(t, sql, "ALTER TABLE analytics_runtime_state ADD COLUMN IF NOT EXISTS usd_to_cny_rate NUMERIC(20,8) NOT NULL DEFAULT 7.2")
	require.Contains(t, sql, "DROP FUNCTION IF EXISTS analytics_resolve_log(usage_logs)")
	require.Contains(t, sql, "CREATE FUNCTION analytics_resolve_log(ul usage_logs) RETURNS SETOF analytics_daily")
	require.Contains(t, sql, "ROUND(COALESCE(ul.actual_cost,0)*COALESCE((SELECT usd_to_cny_rate FROM analytics_runtime_state WHERE id=1),7.2),12)")
	require.Contains(t, sql, "request_cost,billed_cost_cny)")
	require.Contains(t, sql, "billed_cost_cny=analytics_archived_daily.billed_cost_cny+EXCLUDED.billed_cost_cny")
	require.NotContains(t, sql, "CREATE INDEX")
	require.NotContains(t, sql, "UPDATE analytics_daily")
	require.NotContains(t, sql, "UPDATE analytics_monthly")
}
