package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 7. WAL / BgWriter / 检查点（sys_stat_bgwriter）
// =========================================================================

func (e *Exporter) collectWALAndCheckpointMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			COALESCE(checkpoints_timed, 0)::float,
			COALESCE(checkpoints_req, 0)::float,
			COALESCE(checkpoint_write_time, 0)::float,
			COALESCE(checkpoint_sync_time, 0)::float,
			COALESCE(buffers_checkpoint, 0)::float,
			COALESCE(buffers_clean, 0)::float,
			COALESCE(maxwritten_clean, 0)::float,
			COALESCE(buffers_backend, 0)::float,
			COALESCE(buffers_alloc, 0)::float
		FROM sys_stat_bgwriter
	`
	var cpTimed, cpReq, cpWriteTime, cpSyncTime float64
	var bufCp, bufClean, maxClean, bufBackend, bufAlloc float64
	err := db.QueryRow(query).Scan(&cpTimed, &cpReq, &cpWriteTime, &cpSyncTime,
		&bufCp, &bufClean, &maxClean, &bufBackend, &bufAlloc)
	if err != nil {
		log.Printf("Error querying bgwriter/WAL metrics: %v", err)
		return
	}
	e.emitCounter(ch, "kingbase_checkpoints_timed_total",
		"Scheduled checkpoints.", nil, cpTimed)
	e.emitCounter(ch, "kingbase_checkpoints_req_total",
		"Requested checkpoints.", nil, cpReq)
	e.emitCounter(ch, "kingbase_checkpoint_write_time_ms_total",
		"Milliseconds spent writing buffers during checkpoints.", nil, cpWriteTime)
	e.emitCounter(ch, "kingbase_checkpoint_sync_time_ms_total",
		"Milliseconds spent syncing buffers during checkpoints.", nil, cpSyncTime)
	e.emitCounter(ch, "kingbase_buffers_checkpoint_total",
		"Buffers written during checkpoints.", nil, bufCp)
	e.emitCounter(ch, "kingbase_buffers_clean_total",
		"Buffers written by background writer.", nil, bufClean)
	e.emitCounter(ch, "kingbase_maxwritten_clean_total",
		"Bgwriter stopped due to max writes.", nil, maxClean)
	e.emitCounter(ch, "kingbase_buffers_backend_total",
		"Buffers written directly by backends.", nil, bufBackend)
	e.emitCounter(ch, "kingbase_buffers_alloc_total",
		"Buffers allocated.", nil, bufAlloc)
}

// =========================================================================
// 8. 归档进程（sys_stat_archiver）—— KES 兼容 PG 的视图
// =========================================================================

func (e *Exporter) collectArchiverMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			COALESCE(archived_count, 0)::float,
			COALESCE(failed_count, 0)::float
		FROM sys_stat_archiver
	`
	var archived, failed float64
	err := db.QueryRow(query).Scan(&archived, &failed)
	if err != nil {
		log.Printf("Info: skipping sys_stat_archiver (view unavailable or not enabled: %v)", err)
		return
	}
	e.emitCounter(ch, "kingbase_archiver_archived_total",
		"Total number of WAL segments successfully archived.", nil, archived)
	e.emitCounter(ch, "kingbase_archiver_failed_total",
		"Total number of WAL segments archive attempts that failed.", nil, failed)
}
