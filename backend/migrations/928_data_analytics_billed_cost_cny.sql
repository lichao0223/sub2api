-- Keep each ADD COLUMN on PostgreSQL's metadata-only fast path. The existing
-- analytics tables can be large, so never backfill them in this migration.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

ALTER TABLE analytics_runtime_state
    ADD COLUMN IF NOT EXISTS usd_to_cny_rate NUMERIC(20,8) NOT NULL DEFAULT 7.2;
ALTER TABLE analytics_daily
    ADD COLUMN IF NOT EXISTS billed_cost_cny NUMERIC(20,12) NOT NULL DEFAULT 0;
ALTER TABLE analytics_archived_daily
    ADD COLUMN IF NOT EXISTS billed_cost_cny NUMERIC(20,12) NOT NULL DEFAULT 0;
ALTER TABLE analytics_monthly
    ADD COLUMN IF NOT EXISTS billed_cost_cny NUMERIC(20,12) NOT NULL DEFAULT 0;

-- RETURNS SETOF analytics_daily is positional: the new measure must be last.
DROP FUNCTION IF EXISTS analytics_resolve_log(usage_logs);
CREATE FUNCTION analytics_resolve_log(ul usage_logs) RETURNS SETOF analytics_daily
LANGUAGE sql STABLE AS $$
WITH resolved AS (
    SELECT COALESCE(m.target_user_id,ul.user_id) uid, a.id aid,
      COALESCE(NULLIF(BTRIM(ul.upstream_model),''),NULLIF(BTRIM(ul.model),''),'(unknown)') model,
      COALESCE(c.cost_mode,'metered') mode,
      CASE WHEN c.cost_mode='fixed' THEN COALESCE(c.subscription_unit_id,0) ELSE COALESCE(c.plan_id,0) END source_id,
      COALESCE(su.name,p.name,CASE WHEN c.cost_mode='excluded' THEN '不计成本' ELSE '待配置' END) source,
      CASE WHEN c.cost_mode='excluded' THEN ''
        WHEN c.id IS NULL THEN 'missing_account_config'
        WHEN c.cost_mode='fixed' AND (su.id IS NULL OR ul.created_at<su.effective_from OR (su.effective_to IS NOT NULL AND ul.created_at>=su.effective_to)) THEN 'missing_subscription'
        WHEN c.cost_mode='fixed' AND uv.id IS NULL THEN 'missing_subscription_version'
        WHEN c.cost_mode='fixed' THEN ''
        WHEN v.id IS NULL THEN 'missing_plan_version'
        WHEN mp.id IS NULL THEN 'missing_model_price' ELSE '' END issue,
      mp.*,COALESCE((SELECT NULLIF(period->>'multiplier','')::numeric
        FROM jsonb_array_elements(COALESCE(mp.time_pricing->'periods','[]'::jsonb)) period
        WHERE (COALESCE((mp.time_pricing->>'weekdays_only')::boolean,FALSE)=FALSE
          OR EXTRACT(ISODOW FROM (ul.created_at AT TIME ZONE COALESCE(mp.time_pricing->>'timezone','Asia/Shanghai'))) BETWEEN 1 AND 5)
          AND (ul.created_at AT TIME ZONE COALESCE(mp.time_pricing->>'timezone','Asia/Shanghai'))::time >= (period->>'start_time')::time
          AND ((period->>'end_time') IN ('00:00','00:00:00')
            OR (ul.created_at AT TIME ZONE COALESCE(mp.time_pricing->>'timezone','Asia/Shanghai'))::time < (period->>'end_time')::time)
        LIMIT 1),1) multiplier
    FROM (SELECT 1) seed
    LEFT JOIN user_usage_migrations m ON m.source_user_id=ul.user_id
    LEFT JOIN LATERAL(SELECT * FROM analytics_assignments x WHERE x.user_id=COALESCE(m.target_user_id,ul.user_id)
        AND x.effective_from<=ul.created_at AND(x.effective_to IS NULL OR x.effective_to>ul.created_at)
        ORDER BY x.effective_from DESC LIMIT 1)a ON TRUE
    LEFT JOIN LATERAL(SELECT * FROM account_cost_configs x WHERE x.account_id=ul.account_id
        AND x.effective_from<=ul.created_at AND(x.effective_to IS NULL OR x.effective_to>ul.created_at)
        ORDER BY x.effective_from DESC LIMIT 1)c ON TRUE
    LEFT JOIN cost_plans p ON p.id=c.plan_id
    LEFT JOIN cost_subscription_units su ON su.id=c.subscription_unit_id
    LEFT JOIN LATERAL(SELECT x.id FROM cost_subscription_unit_versions x WHERE x.subscription_unit_id=c.subscription_unit_id
        AND x.effective_from<=ul.created_at AND(x.effective_to IS NULL OR x.effective_to>ul.created_at)
        ORDER BY x.effective_from DESC LIMIT 1)uv ON TRUE
    LEFT JOIN LATERAL(SELECT * FROM cost_plan_versions x WHERE x.plan_id=c.plan_id
        AND x.effective_from<=ul.created_at AND(x.effective_to IS NULL OR x.effective_to>ul.created_at)
        ORDER BY x.version_no DESC LIMIT 1)v ON TRUE
    LEFT JOIN cost_model_prices mp ON mp.plan_version_id=v.id
        AND mp.upstream_model=COALESCE(NULLIF(BTRIM(ul.upstream_model),''),ul.model)
)
SELECT (ul.created_at AT TIME ZONE 'Asia/Shanghai')::date,uid,COALESCE(aid,0),model,mode,source_id,source,issue,
  GREATEST(ul.input_tokens,0)::bigint,GREATEST(ul.output_tokens,0)::bigint,
  GREATEST(ul.cache_creation_tokens,0)::bigint,GREATEST(ul.cache_read_tokens,0)::bigint,1::bigint,
  CASE WHEN COALESCE(ul.input_tokens,0)::bigint+COALESCE(ul.output_tokens,0)+COALESCE(ul.cache_creation_tokens,0)+COALESCE(ul.cache_read_tokens,0)>0
    OR COALESCE(ul.image_count,0)>0 OR COALESCE(ul.video_count,0)>0
    OR GREATEST(ul.image_input_tokens,0)>0 OR GREATEST(ul.image_output_tokens,0)>0
    OR ul.billing_mode IN('per_request','request','hybrid') OR billing_mode IN('request','hybrid') THEN 1 ELSE 0 END::bigint,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('token','hybrid') THEN ROUND(GREATEST(ul.input_tokens,0)*input_price_cny/1000000*multiplier,12) ELSE 0 END,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('token','hybrid') THEN ROUND(GREATEST(ul.output_tokens,0)*output_price_cny/1000000*multiplier,12) ELSE 0 END,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('token','hybrid') THEN ROUND(GREATEST(ul.cache_creation_tokens,0)*cache_write_price_cny/1000000*multiplier,12) ELSE 0 END,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('token','hybrid') THEN ROUND(GREATEST(ul.cache_read_tokens,0)*cache_read_price_cny/1000000*multiplier,12) ELSE 0 END,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('token','hybrid') THEN
    ROUND((GREATEST(ul.image_input_tokens,0)*image_input_price_cny+GREATEST(ul.image_output_tokens,0)*image_output_price_cny)/1000000*multiplier,12) ELSE 0 END,
  CASE WHEN mode='metered' AND issue='' AND billing_mode IN('request','hybrid') THEN ROUND(per_request_price_cny*multiplier,12) ELSE 0 END,
  ROUND(COALESCE(ul.actual_cost,0)*COALESCE((SELECT usd_to_cny_rate FROM analytics_runtime_state WHERE id=1),7.2),12)
FROM resolved
$$;


CREATE OR REPLACE FUNCTION analytics_archive_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT (SELECT activated FROM analytics_runtime_state WHERE id=1) THEN RETURN NULL; END IF;
  IF NOT pg_try_advisory_xact_lock(9072028) THEN RAISE EXCEPTION '数据分析正在核算，稍后重试日志清理'; END IF;
  IF EXISTS(SELECT 1 FROM (SELECT DISTINCT (created_at AT TIME ZONE 'Asia/Shanghai')::date AS day FROM analytics_old) x
    LEFT JOIN analytics_bucket_state s USING(day)
    WHERE x.day>=(DATE_TRUNC('month',NOW() AT TIME ZONE 'Asia/Shanghai')-INTERVAL '59 months')::date
      AND (s.day IS NULL OR s.pending_count>0 OR EXISTS(SELECT 1 FROM analytics_dirty_days d WHERE d.day=x.day))) THEN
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
      OR (SELECT COUNT(*) FROM analytics_bucket_state s WHERE s.day>=x.month AND s.day<(x.month+INTERVAL '1 month')::date AND s.pending_count=0)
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