-- Prints the settings of all Runs of a local Core, for "indexer settings". It
-- stands in for the call that Core does not have yet (A3 in pgdb issue 17). Only
-- for one's own computer: the indexer itself never reads Core's database.
--   psql -X -At -f samples/settings.sql "$CORE_DATABASE_URL" > settings.local
SELECT jsonb_pretty(jsonb_build_object(
  'checked_at', now(),
  'runs', coalesce(jsonb_agg(jsonb_build_object(
    'run_id', id, 'course_id', course_id, 'org_id', org_id, 'status', status,
    'access_mode', access_mode, 'access_audience', access_audience,
    'starts_at', starts_at, 'current_rev', current_rev) ORDER BY id), '[]')))
  FROM run;
