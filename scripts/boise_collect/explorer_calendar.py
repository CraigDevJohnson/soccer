"""Read-only examples for checking calendar assumptions against the Boise archive."""

MOVES = """
WITH repeated AS (
    SELECT game_id,
           count(DISTINCT nullif(json_extract(data_json, '$.start_local'), '')) > 1 AS moved_time,
           count(DISTINCT nullif(CAST(json_extract(data_json, '$.field') AS TEXT), '')) > 1 AS moved_field,
           count(DISTINCT json_extract(data_json, '$.home_id', '$.away_id')) = 1 AS same_sides
    FROM game_observations
    GROUP BY game_id
    HAVING count(*) > 1
)
SELECT count(*) AS repeated_games,
       count(*) FILTER (WHERE moved_time) AS changed_start,
       count(*) FILTER (WHERE moved_field) AS changed_field,
       count(*) FILTER (WHERE moved_time OR moved_field) AS changed_either,
       count(*) FILTER (WHERE (moved_time OR moved_field) AND same_sides) AS moved_same_sides
FROM repeated
""".strip()

DROPS = """
WITH lists AS (
    SELECT key, id, lead(id) OVER (PARTITION BY key ORDER BY fetched_at, id) AS next_id
    FROM snapshots
    WHERE kind = 'division'
), compared AS (
    SELECT l.key, a.game_id, b.game_id IS NULL AS disappeared
    FROM lists l
    JOIN game_observations a ON a.snapshot_id = l.id
    LEFT JOIN game_observations b ON b.snapshot_id = l.next_id AND b.game_id = a.game_id
    WHERE l.next_id IS NOT NULL
), history AS (
    SELECT game_id,
           CASE WHEN json_extract(data_json, '$.home_score') IS NULL
                THEN nullif(trim(json_extract(data_json, '$.result'), char(9,10,11,12,13,32,160)), '') END AS marker,
           nullif(json_extract(data_json, '$.field'), '') AS field,
           lag(nullif(json_extract(data_json, '$.field'), '')) OVER (
               PARTITION BY game_id ORDER BY s.fetched_at, s.id
           ) AS previous_field
    FROM game_observations o JOIN snapshots s ON s.id = o.snapshot_id
)
SELECT (SELECT count(DISTINCT key) FROM lists) AS division_sources,
       (SELECT count(DISTINCT key) FROM lists WHERE next_id IS NOT NULL) AS repeated_sources,
       (SELECT count(next_id) FROM lists) AS listing_pairs,
       (SELECT count(DISTINCT game_id) FROM compared) AS games_with_followup,
       (SELECT count(DISTINCT game_id) FROM compared WHERE disappeared) AS disappeared_games,
       (SELECT count(DISTINCT c.game_id) FROM compared c
        JOIN game_observations o ON o.game_id = c.game_id
        JOIN lists l ON l.id = o.snapshot_id
        WHERE c.disappeared AND l.next_id IS NULL AND l.key <> c.key) AS in_other_latest_list,
       count(DISTINCT game_id) FILTER (WHERE marker IS NOT NULL) AS nonnumeric_games,
       count(DISTINCT marker) AS nonnumeric_results,
       count(DISTINCT game_id) FILTER (WHERE previous_field IS NOT NULL AND field IS NULL) AS field_cleared_games
FROM history
""".strip()

LENGTHS = """
WITH ranked AS (
    SELECT id, game_minutes, dense_rank() OVER (ORDER BY season_number DESC) AS session_rank
    FROM divisions
    WHERE season_number IS NOT NULL
), starts AS (
    SELECT t.division_id, CAST(strftime('%s', g.start_local) AS INTEGER) AS kickoff,
           nullif(CAST(json_extract(g.data_json, '$.field') AS TEXT), '') AS field
    FROM games g LEFT JOIN teams t ON t.id = g.home_id
), gaps AS (
    SELECT division_id, field IS NOT NULL AND kickoff IS NOT NULL AS usable,
           lead(kickoff) OVER (PARTITION BY division_id, field ORDER BY kickoff) - kickoff AS within_gap,
           CASE WHEN count(*) OVER (PARTITION BY field, kickoff) > 1 THEN 0
                ELSE lead(kickoff) OVER (PARTITION BY field ORDER BY kickoff) - kickoff END AS any_gap
    FROM starts
), per_division AS (
    SELECT d.session_rank, d.game_minutes, count(g.division_id) AS games,
           count(*) FILTER (WHERE g.usable) AS timed_field_games,
           min(g.within_gap) FILTER (WHERE g.usable AND d.game_minutes <> 45) / 60.0 AS within_minutes,
           min(g.any_gap) FILTER (WHERE g.usable AND d.game_minutes <> 45) / 60.0 AS any_minutes
    FROM ranked d LEFT JOIN gaps g ON g.division_id = d.id
    WHERE d.session_rank <= 4
    GROUP BY d.id
)
SELECT session_rank, game_minutes, count(*) AS divisions,
       count(*) FILTER (WHERE games = 0) AS divisions_without_games,
       sum(games) AS games, sum(timed_field_games) AS timed_field_games,
       within_minutes AS min_gap_in_division, any_minutes AS min_gap_any_division
FROM per_division
GROUP BY session_rank, game_minutes, within_minutes, any_minutes
ORDER BY session_rank, game_minutes, within_minutes, any_minutes
""".strip()

PENDING = """
WITH missing_sides AS (
    SELECT DISTINCT s.id AS snapshot_id, substr(w.value, 1, instr(w.value, ':') - 1) AS subject
    FROM snapshots s, json_each(s.warnings_json) w
    WHERE substr(w.value, instr(w.value, ':')) IN (
        ': home_team metadata unavailable', ': visitor_team metadata unavailable'
    )
), observations AS (
    SELECT o.game_id, s.fetched_at,
           row_number() OVER (PARTITION BY o.game_id ORDER BY s.fetched_at, s.id) AS sighting,
           coalesce(nullif(json_extract(o.data_json, '$.start_local'), ''),
                    nullif(json_extract(o.data_json, '$.start_utc'), '')) IS NOT NULL AS timed,
           CAST(strftime('%s', json_extract(o.data_json, '$.start_utc')) AS INTEGER) AS kickoff,
           nullif(json_extract(o.data_json, '$.field'), '') IS NULL AS missing_field,
           nullif(json_extract(o.data_json, '$.home_id'), '') IS NULL
             OR nullif(json_extract(o.data_json, '$.away_id'), '') IS NULL
             OR m.snapshot_id IS NOT NULL AS missing_side
    FROM game_observations o JOIN snapshots s ON s.id = o.snapshot_id
    LEFT JOIN missing_sides m ON m.snapshot_id = s.id AND m.subject = 'game ' || o.game_id
), first_seen AS (
    SELECT (SELECT count(*) FROM game_observations) AS observations,
           count(*) AS games, count(*) FILTER (WHERE timed) AS timed_at_first_sight,
           count(*) FILTER (WHERE fetched_at < kickoff) AS first_seen_before_kickoff,
           count(*) FILTER (WHERE timed AND missing_field) AS first_missing_field,
           count(*) FILTER (WHERE timed AND missing_side) AS first_missing_side,
           count(*) FILTER (WHERE timed AND (missing_field OR missing_side)) AS first_pending
    FROM observations
    WHERE sighting = 1
), pending AS (
    SELECT (kickoff - fetched_at) / 3600.0 AS hours,
           row_number() OVER (PARTITION BY game_id ORDER BY sighting) AS pending_sighting
    FROM observations
    WHERE timed AND (missing_field OR missing_side)
), pending_counts AS (
    SELECT count(*) AS pending_observations,
           count(*) FILTER (WHERE pending_sighting = 1) AS ever_pending,
           count(*) FILTER (WHERE pending_sighting = 1 AND hours <= 0) AS pending_at_or_after_kickoff,
           count(*) FILTER (WHERE pending_sighting = 1 AND hours IS NULL) AS pending_without_utc
    FROM pending
), leads AS (
    SELECT hours, row_number() OVER (ORDER BY hours) AS position, count(*) OVER () AS n
    FROM pending
    WHERE pending_sighting = 1 AND hours > 0
), lead_stats AS (
    SELECT count(*) AS pending_before_kickoff,
           avg(hours) FILTER (WHERE position IN ((n+1)/2, (n+2)/2)) AS median_lead_hours,
           max(hours) FILTER (WHERE position = (9*n+9)/10) AS p90_lead_hours
    FROM leads
)
SELECT first_seen.*, 1.0 * first_pending / games AS first_pending_share, pending_counts.*, lead_stats.*
FROM first_seen CROSS JOIN pending_counts CROSS JOIN lead_stats
""".strip()
