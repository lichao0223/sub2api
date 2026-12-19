-- Release usage_logs retention cleanup when a day has pending (uncostable) requests.
--
-- analytics_bucket_state.pending_count counts requests whose accounting issue is
-- non-empty (missing_account_config / missing_model_price). Those flags can stay
-- non-zero forever (e.g. accounts that only got a cost config later), and the
-- cleanup guard treated them as "accounting still in progress", so the retention
-- job could never delete any raw request for such a day.
--
-- The guard now blocks cleanup only when the day has no bucket state at all or
-- is still dirty (queued for recalculation). The 12-month archive guard likewise
-- checks that the whole month has a bucket state per day instead of requiring
-- pending_count=0.
CREATE OR REPLACE FUNCTION analytics_archive_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT (SELECT activated FROM analytics_runtime_state WHERE id=1) THEN RETURN NULL; END IF;
  IF NOT pg_try_advisory_xact_lock(9072028) THEN RAISE EXCEPTION '数据分析正在核算，稍后重试日志清理'; END IF;
  IF EXISTS(SELECT 1 FROM (SELECT DISTINCT (created_at AT TIME ZONE 'Asia/Shanghai')::date AS day FROM analytics_old) x
    LEFT JOIN analytics_bucket_state s USING(day)
    WHERE x.day>=(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '59 months')::date
      AND (s.day IS NULL OR EXISTS(SELECT 1 FROM analytics_dirty_days d WHERE d.day=x.day))) THEN
    RAISE EXCEPTION '数据分析尚未完整核算，暂不能清理该范围的请求日志';
  END IF;
  IF current_setting('sub2api.analytics_delete_mode',TRUE)='correction' THEN
    IF EXISTS(SELECT 1 FROM analytics_bucket_state s WHERE s.detail_pruned AND DATE_TRUNC('month',s.day) IN
      (SELECT DISTINCT DATE_TRUNC('month',created_at AT TIME ZONE 'Asia/Shanghai') FROM analytics_old)) THEN
      RAISE EXCEPTION '历史日明细已清理，无法精确修正已发布统计';
    END IF;
    INSERT INTO analytics_dirty_days(day,reason)
    SELECT DISTINCT (created_at AT TIME ZONE 'Asia/Shanghai')::date,'correction' FROM analytics_old
      WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date>=(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '59 months')::date
      AND (created_at AT TIME ZONE 'Asia/Shanghai')::date<=(NOW() AT TIME ZONE 'Asia/Shanghai')::date
    ON CONFLICT(day) DO UPDATE SET version=analytics_dirty_days.version+1,changed_at=NOW(),attempts=0,last_error='';
    RETURN NULL;
  END IF;
  -- Outside daily retention no baseline is kept: freeze only after the entire
  -- month is accounted, before any raw subset can disappear.
  IF EXISTS(
    SELECT 1 FROM (SELECT DISTINCT DATE_TRUNC('month',created_at AT TIME ZONE 'Asia/Shanghai')::date AS month FROM analytics_old
      WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date<(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '12 months')::date
        AND (created_at AT TIME ZONE 'Asia/Shanghai')::date>=(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '59 months')::date) x
    WHERE EXISTS(SELECT 1 FROM analytics_dirty_days d WHERE DATE_TRUNC('month',d.day)::date=x.month)
      OR (SELECT COUNT(*) FROM analytics_bucket_state s WHERE s.day>=x.month AND s.day<(x.month+INTERVAL '1 month')::date)
        <>EXTRACT(DAY FROM x.month+INTERVAL '1 month'-INTERVAL '1 day')
  ) THEN RAISE EXCEPTION '历史月份尚未整月完成核算，暂不能清理原始请求'; END IF;
  UPDATE analytics_bucket_state s SET detail_pruned=TRUE
    WHERE DATE_TRUNC('month',s.day)::date IN(SELECT DISTINCT DATE_TRUNC('month',created_at AT TIME ZONE 'Asia/Shanghai')::date FROM analytics_old
      WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date<(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '12 months')::date);
  INSERT INTO analytics_archived_daily(
    day,user_id,attribution,model,mode,source_id,source,issue,input,output,cache_write,cache_read,
    requests,valid_requests,input_cost,output_cost,write_cost,read_cost,image_cost,request_cost,billed_cost_cny)
  SELECT f.day,f.user_id,f.attribution,f.model,f.mode,f.source_id,MAX(f.source),f.issue,
    SUM(f.input),SUM(f.output),SUM(f.cache_write),SUM(f.cache_read),SUM(f.requests),SUM(f.valid_requests),
    SUM(f.input_cost),SUM(f.output_cost),SUM(f.write_cost),SUM(f.read_cost),SUM(f.image_cost),SUM(f.request_cost),SUM(f.billed_cost_cny)
  FROM analytics_old o CROSS JOIN LATERAL analytics_resolve_log(o::usage_logs) f
  WHERE f.day>=(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '12 months')::date
  GROUP BY f.day,f.user_id,f.attribution,f.model,f.mode,f.source_id,f.issue
  ON CONFLICT(day,user_id,attribution,model,mode,source_id,issue) DO UPDATE SET
    input=analytics_archived_daily.input+EXCLUDED.input,output=analytics_archived_daily.output+EXCLUDED.output,
    cache_write=analytics_archived_daily.cache_write+EXCLUDED.cache_write,cache_read=analytics_archived_daily.cache_read+EXCLUDED.cache_read,
    requests=analytics_archived_daily.requests+EXCLUDED.requests,valid_requests=analytics_archived_daily.valid_requests+EXCLUDED.valid_requests,
    input_cost=analytics_archived_daily.input_cost+EXCLUDED.input_cost,output_cost=analytics_archived_daily.output_cost+EXCLUDED.output_cost,
    write_cost=analytics_archived_daily.write_cost+EXCLUDED.write_cost,read_cost=analytics_archived_daily.read_cost+EXCLUDED.read_cost,
    image_cost=analytics_archived_daily.image_cost+EXCLUDED.image_cost,request_cost=analytics_archived_daily.request_cost+EXCLUDED.request_cost,
    billed_cost_cny=analytics_archived_daily.billed_cost_cny+EXCLUDED.billed_cost_cny;
  UPDATE analytics_bucket_state s SET archived_count=s.archived_count+x.n,archived_until=GREATEST(s.archived_until,x.last_at)
  FROM(SELECT (created_at AT TIME ZONE 'Asia/Shanghai')::date AS day,COUNT(*) n,MAX(created_at) last_at FROM analytics_old GROUP BY 1)x WHERE s.day=x.day;
  RETURN NULL;
END $$;
