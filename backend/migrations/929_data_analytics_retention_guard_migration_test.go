package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnalyticsRetentionGuardMigration(t *testing.T) {
	content, err := FS.ReadFile("929_data_analytics_retention_guard.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "CREATE OR REPLACE FUNCTION analytics_archive_deleted() RETURNS trigger LANGUAGE plpgsql AS $$")
	// Pending (uncostable) requests must no longer block cleanup; a missing
	// bucket or a dirty day still must.
	require.NotContains(t, sql, "s.pending_count>0")
	require.Contains(t, sql, "AND (s.day IS NULL OR EXISTS(SELECT 1 FROM analytics_dirty_days d WHERE d.day=x.day))) THEN")
	// The 12-month archive guard checks daily bucket coverage, not pending_count.
	require.NotContains(t, sql, "s.pending_count=0")
	require.Contains(t, sql, "OR (SELECT COUNT(*) FROM analytics_bucket_state s WHERE s.day>=x.month AND s.day<(x.month+INTERVAL '1 month')::date) <>EXTRACT(DAY FROM x.month+INTERVAL '1 month'-INTERVAL '1 day')")
	require.Contains(t, sql, "RAISE EXCEPTION '数据分析尚未完整核算，暂不能清理该范围的请求日志'")
	require.Contains(t, sql, "RAISE EXCEPTION '历史月份尚未整月完成核算，暂不能清理原始请求'")
	// Archiving on delete stays intact.
	require.Contains(t, sql, "ON CONFLICT(day,user_id,attribution,model,mode,source_id,issue) DO UPDATE SET")
	require.Contains(t, sql, "billed_cost_cny=analytics_archived_daily.billed_cost_cny+EXCLUDED.billed_cost_cny")
	require.NotContains(t, sql, "UPDATE analytics_daily")
	require.NotContains(t, sql, "UPDATE analytics_monthly")
}
