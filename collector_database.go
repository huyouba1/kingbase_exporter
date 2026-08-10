package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 2. 事务 & 缓存命中率 & 按库维度（sys_stat_database）
// =========================================================================

func (e *Exporter) collectDatabaseStats(db *sql.DB, ch chan<- prometheus.Metric) {
	e.collectCacheHitRatio(db, ch)
	e.collectTransactionMetrics(db, ch)
	e.collectPerDatabaseStats(db, ch)
}

func (e *Exporter) collectCacheHitRatio(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			CASE WHEN (sum(blks_hit) + sum(blks_read)) = 0 THEN 100
			     ELSE sum(blks_hit) * 100.0 / (sum(blks_hit) + sum(blks_read))
			END
		FROM sys_stat_database
	`
	e.collectSingleValue(db, ch,
		"kingbase_cache_hit_ratio_percent",
		"Global cache hit ratio % across all databases.",
		query,
	)
}

func (e *Exporter) collectTransactionMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `SELECT COALESCE(sum(xact_commit), 0)::float, COALESCE(sum(xact_rollback), 0)::float FROM sys_stat_database`
	var commits, rollbacks float64
	err := db.QueryRow(query).Scan(&commits, &rollbacks)
	if err != nil {
		log.Printf("Error querying transaction metrics: %v", err)
		return
	}
	e.emitCounter(ch, "kingbase_transactions_committed_total",
		"Total transactions committed across all databases.", nil, commits)
	e.emitCounter(ch, "kingbase_transactions_rolledback_total",
		"Total transactions rolled back across all databases.", nil, rollbacks)
}

// collectPerDatabaseStats 采集按库维度的统计指标。
func (e *Exporter) collectPerDatabaseStats(db *sql.DB, ch chan<- prometheus.Metric) {
	coreQuery := `
		SELECT
			datname,
			numbackends,
			xact_commit,
			xact_rollback,
			blks_read,
			blks_hit,
			tup_returned,
			tup_fetched,
			tup_inserted,
			tup_updated,
			tup_deleted,
			conflicts,
			deadlocks,
			temp_files,
			temp_bytes
		FROM sys_stat_database
		WHERE datname IS NOT NULL
	`
	rows, err := db.Query(coreQuery)
	if err != nil {
		log.Printf("Error querying per-database stats: %v", err)
		return
	}

	type coreStats struct {
		numbackends, xactCommit, xactRollback, blksRead, blksHit     float64
		tupReturned, tupFetched, tupInserted, tupUpdated, tupDeleted float64
		conflicts, deadlocks, tempFiles, tempBytes                   float64
	}
	labels := []string{"datname"}

	for rows.Next() {
		var datname string
		var s coreStats
		err := rows.Scan(&datname, &s.numbackends, &s.xactCommit, &s.xactRollback,
			&s.blksRead, &s.blksHit, &s.tupReturned, &s.tupFetched,
			&s.tupInserted, &s.tupUpdated, &s.tupDeleted,
			&s.conflicts, &s.deadlocks, &s.tempFiles, &s.tempBytes)
		if err != nil {
			log.Printf("Error scanning per-database stats for %s: %v", datname, err)
			continue
		}
		e.emitGauge(ch, "kingbase_database_connections",
			"Current number of connections per database.", labels, s.numbackends, datname)
		e.emitCounter(ch, "kingbase_db_xact_commit_total",
			"Transactions committed per database.", labels, s.xactCommit, datname)
		e.emitCounter(ch, "kingbase_db_xact_rollback_total",
			"Transactions rolled back per database.", labels, s.xactRollback, datname)
		e.emitCounter(ch, "kingbase_db_blks_read_total",
			"Blocks read from disk per database.", labels, s.blksRead, datname)
		e.emitCounter(ch, "kingbase_db_blks_hit_total",
			"Blocks found in shared buffer per database.", labels, s.blksHit, datname)

		totalBlks := s.blksHit + s.blksRead
		if totalBlks > 0 {
			e.emitGauge(ch, "kingbase_db_cache_hit_ratio_percent",
				"Cache hit ratio percent per database.", labels, s.blksHit*100.0/totalBlks, datname)
		} else {
			e.emitGauge(ch, "kingbase_db_cache_hit_ratio_percent",
				"Cache hit ratio percent per database.", labels, 100.0, datname)
		}

		e.emitCounter(ch, "kingbase_db_tup_returned_total",
			"Tuples returned by queries per database.", labels, s.tupReturned, datname)
		e.emitCounter(ch, "kingbase_db_tup_fetched_total",
			"Tuples fetched from tables per database.", labels, s.tupFetched, datname)
		e.emitCounter(ch, "kingbase_db_tup_inserted_total",
			"Tuples inserted per database.", labels, s.tupInserted, datname)
		e.emitCounter(ch, "kingbase_db_tup_updated_total",
			"Tuples updated per database.", labels, s.tupUpdated, datname)
		e.emitCounter(ch, "kingbase_db_tup_deleted_total",
			"Tuples deleted per database.", labels, s.tupDeleted, datname)
		e.emitCounter(ch, "kingbase_db_conflicts_total",
			"Recovery conflicts cancelled per database.", labels, s.conflicts, datname)
		e.emitCounter(ch, "kingbase_db_deadlocks_total",
			"Deadlocks detected per database.", labels, s.deadlocks, datname)
		e.emitCounter(ch, "kingbase_db_temp_files_total",
			"Temp files created per database.", labels, s.tempFiles, datname)
		e.emitCounter(ch, "kingbase_db_temp_bytes_total",
			"Bytes written to temp files per database.", labels, s.tempBytes, datname)
	}
	if err := rows.Err(); err != nil {
		log.Printf("Error iterating per-database stats: %v", err)
	}
}
