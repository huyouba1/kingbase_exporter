package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 1. 连接与会话指标（sys_stat_activity / sys_settings）
// =========================================================================

func (e *Exporter) collectConnectionMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	// 1.1 活跃连接数
	e.collectSingleValue(db, ch,
		"kingbase_active_connections",
		"Number of active connections (state='active').",
		"SELECT count(*) FROM sys_stat_activity WHERE state = 'active'",
	)

	// 1.2 总连接数
	e.collectSingleValue(db, ch,
		"kingbase_connections_total",
		"Total number of connections regardless of state.",
		"SELECT count(*) FROM sys_stat_activity",
	)

	// 1.3 空闲连接数
	e.collectSingleValue(db, ch,
		"kingbase_connections_idle",
		"Number of idle connections (state='idle').",
		"SELECT count(*) FROM sys_stat_activity WHERE state = 'idle'",
	)

	// 1.4 空闲事务中
	e.collectSingleValue(db, ch,
		"kingbase_connections_idle_in_transaction",
		"Number of connections idle in a transaction.",
		"SELECT count(*) FROM sys_stat_activity WHERE state = 'idle in transaction'",
	)

	// 1.5 等待资源的连接（基于 wait_event，不要使用新版本已删除的 waiting 列）
	e.collectSingleValue(db, ch,
		"kingbase_connections_waiting",
		"Number of connections waiting on a wait_event (excluding CPU/active).",
		"SELECT count(*) FROM sys_stat_activity WHERE wait_event IS NOT NULL AND state <> 'idle'",
	)

	// 1.6 最大连接数 + 连接使用率
	e.collectMaxConnectionsAndUsage(db, ch)

	// 1.7 按状态分组
	e.collectConnectionsByState(db, ch)

	// 1.8 按数据库分组
	e.collectConnectionsByDatabase(db, ch)
}

func (e *Exporter) collectMaxConnectionsAndUsage(db *sql.DB, ch chan<- prometheus.Metric) {
	var maxConn float64
	err := db.QueryRow("SELECT setting::float FROM sys_settings WHERE name = 'max_connections'").Scan(&maxConn)
	if err != nil {
		log.Printf("Error querying max_connections: %v", err)
		return
	}
	e.emitGauge(ch, "kingbase_max_connections",
		"Maximum number of allowed connections (sys_settings.max_connections).", nil, maxConn)

	var totalConn float64
	err = db.QueryRow("SELECT count(*) FROM sys_stat_activity").Scan(&totalConn)
	if err != nil {
		log.Printf("Error querying total connections for usage: %v", err)
		return
	}
	if maxConn > 0 {
		e.emitGauge(ch, "kingbase_connection_usage_ratio",
			"Ratio of used connections vs max_connections (0~1).", nil, totalConn/maxConn)
	}
}

func (e *Exporter) collectConnectionsByState(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT COALESCE(state, 'unknown'), count(*)
		FROM sys_stat_activity
		GROUP BY state
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying connections by state: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var state string
		var count float64
		if err := rows.Scan(&state, &count); err != nil {
			log.Printf("Error scanning connections by state: %v", err)
			continue
		}
		e.emitGauge(ch, "kingbase_connections_by_state",
			"Number of connections grouped by state label.",
			[]string{"state"}, count, state)
	}
}

func (e *Exporter) collectConnectionsByDatabase(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT COALESCE(datname, 'null'), count(*)
		FROM sys_stat_activity
		GROUP BY datname
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying connections by database: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var datname string
		var count float64
		if err := rows.Scan(&datname, &count); err != nil {
			log.Printf("Error scanning connections by database: %v", err)
			continue
		}
		e.emitGauge(ch, "kingbase_connections_by_database",
			"Number of connections grouped by database label.",
			[]string{"datname"}, count, datname)
	}
}
