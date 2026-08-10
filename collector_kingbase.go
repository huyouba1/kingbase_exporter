package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 9. 主备复制（sys_stat_replication）—— 以 pid / state / sync_state 为 label
// =========================================================================

func (e *Exporter) collectReplicationMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			pid::float,
			COALESCE(usename, 'null'),
			COALESCE(application_name, 'null'),
			COALESCE(client_addr, '0.0.0.0'),
			COALESCE(state, 'null'),
			COALESCE(sync_state, 'null'),
			GREATEST(COALESCE(sys_wal_lsn_diff(sent_lsn, replay_lsn), 0), 0)::float AS replay_lag_bytes,
			GREATEST(COALESCE(sys_wal_lsn_diff(sent_lsn, write_lsn), 0), 0)::float  AS write_lag_bytes,
			GREATEST(COALESCE(sys_wal_lsn_diff(sent_lsn, flush_lsn), 0), 0)::float  AS flush_lag_bytes
		FROM sys_stat_replication
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Info: skipping sys_stat_replication (view unavailable: %v)", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var pid float64
		var usename, app, addr, state, syncState string
		var replayLag, writeLag, flushLag float64
		if err := rows.Scan(&pid, &usename, &app, &addr, &state, &syncState,
			&replayLag, &writeLag, &flushLag); err != nil {
			log.Printf("Error scanning replication stat: %v", err)
			continue
		}
		labels := []string{"pid", "usename", "application_name", "client_addr", "state", "sync_state"}
		values := []string{intToStr(pid), usename, app, addr, state, syncState}

		e.emitGauge(ch, "kingbase_replication_lag_replay_bytes",
			"Bytes lag between sent and replayed LSN per standby.", labels, replayLag, values...)
		e.emitGauge(ch, "kingbase_replication_lag_write_bytes",
			"Bytes lag between sent and standby written LSN.", labels, writeLag, values...)
		e.emitGauge(ch, "kingbase_replication_lag_flush_bytes",
			"Bytes lag between sent and standby flushed to disk LSN.", labels, flushLag, values...)
	}
}

// =========================================================================
// 10. 授权有效期（get_license_validdays）—— V8/V9 通用
// =========================================================================

func (e *Exporter) collectLicenseMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	var validDays float64
	err := db.QueryRow("SELECT get_license_validdays()::float").Scan(&validDays)
	if err != nil {
		log.Printf("Info: skipping license validity (function unavailable: %v)", err)
		return
	}
	e.emitGauge(ch, "kingbase_license_valid_days",
		"Remaining valid days of KingbaseES license. Value -2 means a permanent license.",
		nil, validDays)
}
