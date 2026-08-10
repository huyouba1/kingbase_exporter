package main

import (
	"database/sql"
	"log"
	"sync"

	_ "gitea.com/kingbase/gokb" // KingBase8 Go driver
	"github.com/prometheus/client_golang/prometheus"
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
	e.mu.Lock()
	defer e.mu.Unlock()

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

	// === 3. 数据库/表空间大小 ===
	e.collectSizeMetrics(db, ch)

	// === 4. 查询性能：扫描方式 / 死锁 / 锁 ===
	e.collectQueryPerformanceMetrics(db, ch)

	// === 5. 行级 DML 指标 ===
	e.collectRowLevelMetrics(db, ch)

	// === 6. 临时文件 ===
	e.collectSortAndTempMetrics(db, ch)

	// === 7. WAL / BgWriter / 检查点 ===
	e.collectWALAndCheckpointMetrics(db, ch)

	// === 8. 归档（sys_stat_archiver） ===
	e.collectArchiverMetrics(db, ch)

	// === 9. 主备复制（sys_stat_replication） ===
	e.collectReplicationMetrics(db, ch)

	// === 10. 授权有效期（get_license_validdays） ===
	e.collectLicenseMetrics(db, ch)

}
