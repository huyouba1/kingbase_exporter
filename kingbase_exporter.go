package main

import (
	"database/sql"
	"flag"
	"log"
	"net/http"
	"sync"

	_ "gitea.com/kingbase/gokb" // KingBase8 Go driver
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Exporter 结构体定义了 KingBase8 Exporter 的主要逻辑
type Exporter struct {
	dsn          string // 数据库连接字符串
	mu           sync.Mutex
	up           *prometheus.Desc            // 数据库连接状态
	gaugeMetrics map[string]*prometheus.Desc // 存储所有动态生成的指标描述符
}

// NewExporter 创建一个新的 Exporter 实例
func NewExporter(dsn string) *Exporter {
	return &Exporter{
		dsn: dsn,
		up: prometheus.NewDesc(
			"kingbase_up",
			"Database connection status (1 if connected, 0 otherwise).",
			nil,
			nil,
		),
		gaugeMetrics: make(map[string]*prometheus.Desc),
	}
}

// Describe 实现了 prometheus.Collector 接口的 Describe 方法
func (e *Exporter) Describe(ch chan<- *prometheus.Desc) {
	ch <- e.up
	for _, desc := range e.gaugeMetrics {
		ch <- desc
	}
}

// Collect 实现了 prometheus.Collector 接口的 Collect 方法
func (e *Exporter) Collect(ch chan<- prometheus.Metric) {
	e.mu.Lock()
	defer e.mu.Unlock()

	db, err := sql.Open("kingbase", e.dsn)
	if err != nil {
		log.Printf("Error opening database connection: %v", err)
		ch <- prometheus.MustNewConstMetric(e.up, prometheus.GaugeValue, 0)
		return
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Printf("Error pinging database: %v", err)
		ch <- prometheus.MustNewConstMetric(e.up, prometheus.GaugeValue, 0)
		return
	}

	ch <- prometheus.MustNewConstMetric(e.up, prometheus.GaugeValue, 1)

	e.collectMetrics(db, ch)
}

// collectMetrics 负责调度所有指标收集
func (e *Exporter) collectMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	// === 1. 连接与会话指标 ===
	e.collectConnectionMetrics(db, ch)

	// === 2. 事务与数据库全局统计（sys_stat_database） ===
	e.collectDatabaseStats(db, ch)

	// === 3. 数据库/表空间大小 + 表空间IO统计 ===
	e.collectSizeMetrics(db, ch)

	// === 4. 查询性能：扫描方式 / 死锁 / 锁 ===
	e.collectQueryPerformanceMetrics(db, ch)

	// === 5. 行级 DML 指标 ===
	e.collectRowLevelMetrics(db, ch)

	// === 6. 排序 & 临时文件 ===
	e.collectSortAndTempMetrics(db, ch)

	// === 7. WAL / BgWriter / 检查点 ===
	e.collectWALAndCheckpointMetrics(db, ch)

	// === 8. 归档（sys_stat_archiver） ===
	e.collectArchiverMetrics(db, ch)

	// === 9. 主备复制（sys_stat_replication） ===
	e.collectReplicationMetrics(db, ch)

	// === 10. 授权有效期（get_license_validdays） ===
	e.collectLicenseMetrics(db, ch)

	// === 11. 金仓专有：OS 级 CPU / 内存 / 磁盘 ===
	e.collectKingbaseOSMetrics(db, ch)
}

// =========================================================================
// 1. 连接与会话指标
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

// =========================================================================
// 2. 事务 & 缓存命中率 & 按库维度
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
	query := `SELECT sum(xact_commit), sum(xact_rollback) FROM sys_stat_database`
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

func (e *Exporter) collectPerDatabaseStats(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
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
			temp_bytes,
			sorts,
			sort_rows
		FROM sys_stat_database
		WHERE datname IS NOT NULL
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying per-database stats: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var datname string
		var numbackends, xactCommit, xactRollback, blksRead, blksHit float64
		var tupReturned, tupFetched, tupInserted, tupUpdated, tupDeleted float64
		var conflicts, deadlocks, tempFiles, tempBytes float64
		var sorts, sortRows float64

		err := rows.Scan(&datname, &numbackends, &xactCommit, &xactRollback,
			&blksRead, &blksHit, &tupReturned, &tupFetched,
			&tupInserted, &tupUpdated, &tupDeleted,
			&conflicts, &deadlocks, &tempFiles, &tempBytes,
			&sorts, &sortRows)
		if err != nil {
			log.Printf("Error scanning per-database stats for %s: %v", datname, err)
			continue
		}
		labels := []string{"datname"}

		e.emitGauge(ch, "kingbase_database_connections",
			"Current number of connections per database.", labels, numbackends, datname)
		e.emitCounter(ch, "kingbase_db_xact_commit_total",
			"Transactions committed per database.", labels, xactCommit, datname)
		e.emitCounter(ch, "kingbase_db_xact_rollback_total",
			"Transactions rolled back per database.", labels, xactRollback, datname)
		e.emitCounter(ch, "kingbase_db_blks_read_total",
			"Blocks read from disk per database.", labels, blksRead, datname)
		e.emitCounter(ch, "kingbase_db_blks_hit_total",
			"Blocks found in shared buffer per database.", labels, blksHit, datname)

		totalBlks := blksHit + blksRead
		if totalBlks > 0 {
			e.emitGauge(ch, "kingbase_db_cache_hit_ratio_percent",
				"Cache hit ratio percent per database.", labels, blksHit*100.0/totalBlks, datname)
		} else {
			e.emitGauge(ch, "kingbase_db_cache_hit_ratio_percent",
				"Cache hit ratio percent per database.", labels, 100.0, datname)
		}

		e.emitCounter(ch, "kingbase_db_tup_returned_total",
			"Tuples returned by queries per database.", labels, tupReturned, datname)
		e.emitCounter(ch, "kingbase_db_tup_fetched_total",
			"Tuples fetched from tables per database.", labels, tupFetched, datname)
		e.emitCounter(ch, "kingbase_db_tup_inserted_total",
			"Tuples inserted per database.", labels, tupInserted, datname)
		e.emitCounter(ch, "kingbase_db_tup_updated_total",
			"Tuples updated per database.", labels, tupUpdated, datname)
		e.emitCounter(ch, "kingbase_db_tup_deleted_total",
			"Tuples deleted per database.", labels, tupDeleted, datname)
		e.emitCounter(ch, "kingbase_db_conflicts_total",
			"Recovery conflicts cancelled per database.", labels, conflicts, datname)
		e.emitCounter(ch, "kingbase_db_deadlocks_total",
			"Deadlocks detected per database.", labels, deadlocks, datname)
		e.emitCounter(ch, "kingbase_db_temp_files_total",
			"Temp files created per database.", labels, tempFiles, datname)
		e.emitCounter(ch, "kingbase_db_temp_bytes_total",
			"Bytes written to temp files per database.", labels, tempBytes, datname)
		e.emitCounter(ch, "kingbase_db_sorts_total",
			"Sort operations per database.", labels, sorts, datname)
		e.emitCounter(ch, "kingbase_db_sort_rows_total",
			"Rows sorted per database.", labels, sortRows, datname)
	}
}

// =========================================================================
// 3. 数据库/表空间大小 & 表空间 IO
// =========================================================================
func (e *Exporter) collectSizeMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	e.collectDatabaseSizes(db, ch)
	e.collectTablespaceMetrics(db, ch)
	e.collectTablespaceIOStats(db, ch)

	// 实例总大小
	e.collectSingleValue(db, ch,
		"kingbase_cluster_size_bytes",
		"Total size in bytes of all databases in the instance.",
		"SELECT COALESCE(sum(pg_database_size(datname)), 0)::float FROM sys_database WHERE datallowconn = true",
	)
}

func (e *Exporter) collectDatabaseSizes(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT datname, pg_database_size(datname)::float
		FROM sys_database
		WHERE datallowconn = true
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying database sizes: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var datname string
		var size float64
		if err := rows.Scan(&datname, &size); err != nil {
			log.Printf("Error scanning database size: %v", err)
			continue
		}
		e.emitGauge(ch, "kingbase_database_size_bytes",
			"Size in bytes of each database.", []string{"datname"}, size, datname)
	}
}

func (e *Exporter) collectTablespaceMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT spcname, pg_tablespace_size(spcname)::float
		FROM sys_tablespace
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying tablespace sizes: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var spcname string
		var size float64
		if err := rows.Scan(&spcname, &size); err != nil {
			log.Printf("Error scanning tablespace: %v", err)
			continue
		}
		e.emitGauge(ch, "kingbase_tablespace_size_bytes",
			"Size in bytes of each tablespace.", []string{"tablespace"}, size, spcname)
	}
}

// collectTablespaceIOStats 从 sys_tablespace_io_stats（KES 专有视图）采集表空间 IO 统计
func (e *Exporter) collectTablespaceIOStats(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			spcname,
			COALESCE(read_count, 0)::float,
			COALESCE(write_count, 0)::float,
			COALESCE(read_bytes, 0)::float,
			COALESCE(write_bytes, 0)::float
		FROM sys_tablespace_io_stats
	`
	rows, err := db.Query(query)
	if err != nil {
		// 这个视图可能是新版 KES 才有的，如果不存在就跳过，不影响其他采集
		log.Printf("Info: skipping sys_tablespace_io_stats (view unavailable: %v)", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var spcname string
		var rCount, wCount, rBytes, wBytes float64
		if err := rows.Scan(&spcname, &rCount, &wCount, &rBytes, &wBytes); err != nil {
			log.Printf("Error scanning tablespace IO stat: %v", err)
			continue
		}
		labels := []string{"tablespace"}
		e.emitCounter(ch, "kingbase_tablespace_reads_total",
			"Total read operations per tablespace (sys_tablespace_io_stats).", labels, rCount, spcname)
		e.emitCounter(ch, "kingbase_tablespace_writes_total",
			"Total write operations per tablespace (sys_tablespace_io_stats).", labels, wCount, spcname)
		e.emitCounter(ch, "kingbase_tablespace_read_bytes_total",
			"Total bytes read per tablespace (sys_tablespace_io_stats).", labels, rBytes, spcname)
		e.emitCounter(ch, "kingbase_tablespace_write_bytes_total",
			"Total bytes written per tablespace (sys_tablespace_io_stats).", labels, wBytes, spcname)
	}
}

// =========================================================================
// 4. 查询性能：扫描方式 / 死锁 / 锁
// =========================================================================
func (e *Exporter) collectQueryPerformanceMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	e.collectScanMetrics(db, ch)

	e.collectSingleValue(db, ch,
		"kingbase_deadlocks_total",
		"Total deadlocks detected across all databases.",
		"SELECT COALESCE(sum(deadlocks), 0)::float FROM sys_stat_database",
	)
	e.collectSingleValue(db, ch,
		"kingbase_locks_waiting_sessions",
		"Number of sessions currently waiting on locks (sys_locks not granted).",
		"SELECT count(DISTINCT pid)::float FROM sys_locks WHERE NOT granted",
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
// 5. 行级 DML & 膨胀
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
// 6. 排序 & 临时文件（sys_stat_database 汇总）
// =========================================================================
func (e *Exporter) collectSortAndTempMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT
			COALESCE(sum(sorts), 0)::float,
			COALESCE(sum(sort_rows), 0)::float,
			COALESCE(sum(temp_files), 0)::float,
			COALESCE(sum(temp_bytes), 0)::float
		FROM sys_stat_database
	`
	var sorts, sortRows, tempFiles, tempBytes float64
	err := db.QueryRow(query).Scan(&sorts, &sortRows, &tempFiles, &tempBytes)
	if err != nil {
		log.Printf("Error querying sort metrics: %v", err)
		return
	}
	e.emitCounter(ch, "kingbase_sorts_total",
		"Total sort operations performed.", nil, sorts)
	e.emitCounter(ch, "kingbase_sort_rows_total",
		"Total rows sorted.", nil, sortRows)
	e.emitCounter(ch, "kingbase_temp_files_total",
		"Total temporary files created across all databases.", nil, tempFiles)
	e.emitCounter(ch, "kingbase_temp_bytes_total",
		"Total bytes written to temporary files across all databases.", nil, tempBytes)
}

// =========================================================================
// 7. WAL / BgWriter / 检查点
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
			COALESCE(sent_lsn - replay_lsn, 0)::bigint::float AS replay_lag_bytes,
			COALESCE(sent_lsn - write_lsn, 0)::bigint::float  AS write_lag_bytes,
			COALESCE(sent_lsn - flush_lsn, 0)::bigint::float  AS flush_lag_bytes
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

func intToStr(v float64) string {
	// 简单的将整数型 float 转字符串（如 pid），避免额外依赖
	if v == float64(int64(v)) {
		return int64ToStr(int64(v))
	}
	return "0"
}

func int64ToStr(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	pos := len(buf)
	for v > 0 {
		pos--
		buf[pos] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// =========================================================================
// 10. 授权有效期（KES 专有函数 get_license_validdays）
// =========================================================================
func (e *Exporter) collectLicenseMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	var validDays float64
	err := db.QueryRow("SELECT get_license_validdays()::float").Scan(&validDays)
	if err != nil {
		log.Printf("Info: skipping license validity (function unavailable: %v)", err)
		return
	}
	e.emitGauge(ch, "kingbase_license_valid_days",
		"Remaining valid days of KingbaseES license. Negative indicates already expired.",
		nil, validDays)
}

// =========================================================================
// 11. 金仓 KES 专有 OS 级指标：CPU / 内存 / 磁盘
//     sys_os_usage / sys_memory_usage / sys_disk_usage
// =========================================================================
func (e *Exporter) collectKingbaseOSMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	// 11.1 CPU
	cpuQuery := `
		SELECT
			COALESCE(cpu_usage_percent, 0)::float,
			COALESCE(user_cpu_usage_percent, 0)::float,
			COALESCE(system_cpu_usage_percent, 0)::float
		FROM sys_os_usage
	`
	var cpuTotal, cpuUser, cpuSys float64
	err := db.QueryRow(cpuQuery).Scan(&cpuTotal, &cpuUser, &cpuSys)
	if err != nil {
		log.Printf("Info: skipping sys_os_usage (view unavailable: %v)", err)
	} else {
		e.emitGauge(ch, "kingbase_os_cpu_usage_percent",
			"Overall CPU usage % as reported by KES sys_os_usage.", nil, cpuTotal)
		e.emitGauge(ch, "kingbase_os_cpu_user_percent",
			"User-space CPU usage % as reported by KES sys_os_usage.", nil, cpuUser)
		e.emitGauge(ch, "kingbase_os_cpu_system_percent",
			"System (kernel) CPU usage % as reported by KES sys_os_usage.", nil, cpuSys)
	}

	// 11.2 内存
	memQuery := `
		SELECT
			COALESCE(total_memory, 0)::float,
			COALESCE(used_memory, 0)::float,
			COALESCE(free_memory, 0)::float
		FROM sys_memory_usage
	`
	var memTotal, memUsed, memFree float64
	err = db.QueryRow(memQuery).Scan(&memTotal, &memUsed, &memFree)
	if err != nil {
		log.Printf("Info: skipping sys_memory_usage (view unavailable: %v)", err)
	} else {
		e.emitGauge(ch, "kingbase_os_memory_total_bytes",
			"Total system memory bytes (sys_memory_usage.total_memory).", nil, memTotal)
		e.emitGauge(ch, "kingbase_os_memory_used_bytes",
			"Used memory bytes (sys_memory_usage.used_memory).", nil, memUsed)
		e.emitGauge(ch, "kingbase_os_memory_free_bytes",
			"Free memory bytes (sys_memory_usage.free_memory).", nil, memFree)
		if memTotal > 0 {
			e.emitGauge(ch, "kingbase_os_memory_usage_percent",
				"Memory usage percent (used/total*100).", nil, memUsed*100.0/memTotal)
		}
	}

	// 11.3 磁盘 I/O 全局汇总
	diskQuery := `
		SELECT
			COALESCE(read_bytes_per_second, 0)::float,
			COALESCE(write_bytes_per_second, 0)::float,
			COALESCE(read_latency_ms, 0)::float,
			COALESCE(write_latency_ms, 0)::float
		FROM sys_disk_usage
	`
	var readBps, writeBps, readLat, writeLat float64
	err = db.QueryRow(diskQuery).Scan(&readBps, &writeBps, &readLat, &writeLat)
	if err != nil {
		log.Printf("Info: skipping sys_disk_usage (view unavailable: %v)", err)
		return
	}
	e.emitGauge(ch, "kingbase_os_disk_read_bytes_per_second",
		"Current disk read throughput bytes/sec (sys_disk_usage).", nil, readBps)
	e.emitGauge(ch, "kingbase_os_disk_write_bytes_per_second",
		"Current disk write throughput bytes/sec (sys_disk_usage).", nil, writeBps)
	e.emitGauge(ch, "kingbase_os_disk_read_latency_ms",
		"Current disk read latency in ms (sys_disk_usage).", nil, readLat)
	e.emitGauge(ch, "kingbase_os_disk_write_latency_ms",
		"Current disk write latency in ms (sys_disk_usage).", nil, writeLat)
}

// =========================================================================
// 通用辅助函数
// =========================================================================

// collectSingleValue 收集单个数值指标（Gauge）
func (e *Exporter) collectSingleValue(db *sql.DB, ch chan<- prometheus.Metric, name, help, query string) {
	var value float64
	err := db.QueryRow(query).Scan(&value)
	if err != nil {
		log.Printf("Error querying %s: %v", name, err)
		return
	}
	e.emitGauge(ch, name, help, nil, value)
}

// emitGauge 统一生成并缓存 Gauge 指标
func (e *Exporter) emitGauge(ch chan<- prometheus.Metric, name, help string, labelNames []string, value float64, labelValues ...string) {
	desc := e.ensureDesc(name, help, labelNames)
	ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labelValues...)
}

// emitCounter 统一生成并缓存 Counter 指标
func (e *Exporter) emitCounter(ch chan<- prometheus.Metric, name, help string, labelNames []string, value float64, labelValues ...string) {
	desc := e.ensureDesc(name, help, labelNames)
	ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, value, labelValues...)
}

// ensureDesc 从缓存获取或创建一个指标描述符（key 包含 labelNames 以防冲突）
func (e *Exporter) ensureDesc(name, help string, labelNames []string) *prometheus.Desc {
	key := name
	for _, ln := range labelNames {
		key += "|" + ln
	}
	desc, ok := e.gaugeMetrics[key]
	if !ok {
		desc = prometheus.NewDesc(name, help, labelNames, nil)
		e.gaugeMetrics[key] = desc
	}
	return desc
}

func main() {
	var (
		listenAddress = flag.String("web.listen-address", ":9300", "Address to listen on for web interface and metrics.")
		metricsPath   = flag.String("web.telemetry-path", "/metrics", "Path under which to expose metrics.")
		dsn           = flag.String("kingbase.dsn", "host=localhost port=54321 user=SYSTEM password=123456 dbname=TEST sslmode=disable", "KingBase8 DSN (Data Source Name).")
	)
	flag.Parse()

	log.Printf("Starting KingBase8 Exporter on %s", *listenAddress)

	exporter := NewExporter(*dsn)
	prometheus.MustRegister(exporter)

	http.Handle(*metricsPath, promhttp.Handler())
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html>
			<head><title>KingBase8 Exporter</title></head>
			<body>
			<h1>KingBase8 Exporter</h1>
			<p><a href='` + *metricsPath + `'>Metrics</a></p>
			</body>
			</html>`))
	})

	log.Fatal(http.ListenAndServe(*listenAddress, nil))
}
