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
	// 动态描述所有已知的指标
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

	// 收集指标
	e.collectMetrics(db, ch)
}

// collectMetrics 负责执行 SQL 查询并收集指标
func (e *Exporter) collectMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	// 1. 数据库连接数
	e.collectSingleValue(db, ch,
		"kingbase_active_connections",
		"Number of active connections to the database.",
		"SELECT count(*) FROM sys_stat_activity WHERE state = 'active'",
	)

	// 2. 缓存命中率 (示例，KingBaseES 可能有自己的系统视图)
	// 假设 KingBaseES 兼容 pg_stat_database
	e.collectCacheHitRatio(db, ch)

	// 3. 慢查询数量 (需要进一步配置和查询 sys_stat_statements 或类似视图)
	// 暂时跳过，因为需要安装额外的扩展或配置。

	// 4. 事务指标 (示例，KingBaseES 可能有自己的系统视图)
	// 假设 KingBaseES 兼容 pg_stat_database
	e.collectTransactionMetrics(db, ch)
}

// collectSingleValue 收集单个数值指标
func (e *Exporter) collectSingleValue(db *sql.DB, ch chan<- prometheus.Metric, name, help, query string) {
	var value float64
	err := db.QueryRow(query).Scan(&value)
	if err != nil {
		log.Printf("Error querying %s: %v", name, err)
		return
	}

	desc, ok := e.gaugeMetrics[name]
	if !ok {
		desc = prometheus.NewDesc(name, help, nil, nil)
		e.gaugeMetrics[name] = desc
		// 重新描述以包含新指标，但不能直接使用 ch，因为 ch 的类型是 chan<- prometheus.Metric
		// 实际上，Describe 方法只在注册时调用，这里不需要再次调用

	}

	ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value)
}

// collectCacheHitRatio 收集缓存命中率
func (e *Exporter) collectCacheHitRatio(db *sql.DB, ch chan<- prometheus.Metric) {
	// 这是一个 PostgreSQL 兼容的查询，用于获取缓存命中率
	// KingBaseES 可能有自己的视图，需要根据实际情况调整
	query := `
		SELECT
			sum(blks_hit) * 100 / (sum(blks_hit) + sum(blks_read))
		FROM
			sys_stat_database;
	`
	e.collectSingleValue(db, ch,
		"kingbase_cache_hit_ratio_percent",
		"Database cache hit ratio in percent (blks_hit / (blks_hit + blks_read)). Requires sys_stat_database view.",
		query,
	)
}

// collectTransactionMetrics 收集事务指标
func (e *Exporter) collectTransactionMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	// 这是一个 PostgreSQL 兼容的查询，用于获取事务指标
	// KingBaseES 可能有自己的视图，需要根据实际情况调整
	query := `
		SELECT
			sum(xact_commit),
			sum(xact_rollback)
		FROM
			sys_stat_database;
	`
	var commits, rollbacks float64
	err := db.QueryRow(query).Scan(&commits, &rollbacks)
	if err != nil {
		log.Printf("Error querying transaction metrics: %v", err)
		return
	}

	// 提交事务数
	nameCommit := "kingbase_transactions_committed_total"
	helpCommit := "Total number of transactions committed. Requires sys_stat_database view."
	descCommit, ok := e.gaugeMetrics[nameCommit]
	if !ok {
		descCommit = prometheus.NewDesc(nameCommit, helpCommit, nil, nil)
		e.gaugeMetrics[nameCommit] = descCommit

	}
	ch <- prometheus.MustNewConstMetric(descCommit, prometheus.CounterValue, commits)

	// 回滚事务数
	nameRollback := "kingbase_transactions_rolledback_total"
	helpRollback := "Total number of transactions rolled back. Requires sys_stat_database view."
	descRollback, ok := e.gaugeMetrics[nameRollback]
	if !ok {
		descRollback = prometheus.NewDesc(nameRollback, helpRollback, nil, nil)
		e.gaugeMetrics[nameRollback] = descRollback

	}
	ch <- prometheus.MustNewConstMetric(descRollback, prometheus.CounterValue, rollbacks)
}

func main() {
	// 命令行参数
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
