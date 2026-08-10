package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 4. 查询性能：扫描方式 / 死锁 / 锁（sys_stat_user_tables / sys_locks / sys_stat_database）
// =========================================================================

func (e *Exporter) collectQueryPerformanceMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	e.collectScanMetrics(db, ch)

	e.collectSingleValue(db, ch,
		"kingbase_locks_waiting_sessions",
		"Number of sessions currently waiting on locks (sys_locks not granted).",
		"SELECT count(DISTINCT pid)::float FROM sys_locks WHERE NOT granted",
	)
	e.collectSingleCounter(db, ch,
		"kingbase_deadlocks_total",
		"Total deadlocks detected across all databases.",
		"SELECT COALESCE(sum(deadlocks), 0)::float FROM sys_stat_database",
	)
	e.collectSingleValue(db, ch,
		"kingbase_locks_granted_total",
		"Current number of granted locks held.",
		"SELECT count(*)::float FROM sys_locks WHERE granted",
	)
	e.collectSeqScanRatio(db, ch)
}

func (e *Exporter) collectScanMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT COALESCE(sum(seq_scan), 0)::float, COALESCE(sum(idx_scan), 0)::float
		FROM sys_stat_user_tables
	`
	var seqScan, idxScan float64
	err := db.QueryRow(query).Scan(&seqScan, &idxScan)
	if err != nil {
		log.Printf("Error querying scan metrics: %v", err)
		return
	}
	e.emitCounter(ch, "kingbase_seq_scans_total",
		"Total sequential scans on user tables across the instance.", nil, seqScan)
	e.emitCounter(ch, "kingbase_idx_scans_total",
		"Total index scans on user tables across the instance.", nil, idxScan)
}

func (e *Exporter) collectSeqScanRatio(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			CASE WHEN (COALESCE(sum(seq_scan),0) + COALESCE(sum(idx_scan),0)) = 0 THEN 0
			     ELSE COALESCE(sum(seq_scan),0)::float / (COALESCE(sum(seq_scan),0) + COALESCE(sum(idx_scan),0))
			END
		FROM sys_stat_user_tables
	`
	e.collectSingleValue(db, ch,
		"kingbase_seq_scan_ratio",
		"Ratio of sequential scans to total scans (0~1, lower is better).", query,
	)
}

// =========================================================================
// 5. 行级 DML & 膨胀（sys_stat_user_tables）
// =========================================================================

func (e *Exporter) collectRowLevelMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			COALESCE(sum(n_tup_ins), 0)::float,
			COALESCE(sum(n_tup_upd), 0)::float,
			COALESCE(sum(n_tup_del), 0)::float,
			COALESCE(sum(n_live_tup), 0)::float,
			COALESCE(sum(n_dead_tup), 0)::float
		FROM sys_stat_user_tables
	`
	var ins, upd, del, live, dead float64
	err := db.QueryRow(query).Scan(&ins, &upd, &del, &live, &dead)
	if err != nil {
		log.Printf("Error querying row level metrics: %v", err)
	} else {
		e.emitCounter(ch, "kingbase_rows_inserted_total",
			"Total rows inserted into user tables.", nil, ins)
		e.emitCounter(ch, "kingbase_rows_updated_total",
			"Total rows updated in user tables.", nil, upd)
		e.emitCounter(ch, "kingbase_rows_deleted_total",
			"Total rows deleted from user tables.", nil, del)
		e.emitGauge(ch, "kingbase_live_tuples",
			"Estimated live tuples across user tables.", nil, live)
		e.emitGauge(ch, "kingbase_dead_tuples",
			"Estimated dead tuples needing vacuum.", nil, dead)
	}

	idxUsageQuery := `
		SELECT
			CASE WHEN (COALESCE(sum(idx_scan),0) + COALESCE(sum(seq_scan),0)) = 0 THEN 100
			     ELSE COALESCE(sum(idx_scan),0) * 100.0 / (COALESCE(sum(idx_scan),0) + COALESCE(sum(seq_scan),0))
			END
		FROM sys_stat_user_tables
	`
	e.collectSingleValue(db, ch,
		"kingbase_index_usage_ratio_percent",
		"Index scan ratio % across all user tables (higher is better).", idxUsageQuery,
	)
}

// =========================================================================
// 6. 临时文件（sys_stat_database 汇总）
// =========================================================================

func (e *Exporter) collectSortAndTempMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	tempQuery := `
		SELECT
			COALESCE(sum(temp_files), 0)::float,
			COALESCE(sum(temp_bytes), 0)::float
		FROM sys_stat_database
	`
	var tempFiles, tempBytes float64
	err := db.QueryRow(tempQuery).Scan(&tempFiles, &tempBytes)
	if err != nil {
		log.Printf("Error querying temp file metrics: %v", err)
	} else {
		e.emitCounter(ch, "kingbase_temp_files_total",
			"Total temporary files created across all databases.", nil, tempFiles)
		e.emitCounter(ch, "kingbase_temp_bytes_total",
			"Total bytes written to temporary files across all databases.", nil, tempBytes)
	}
}
