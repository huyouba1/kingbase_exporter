package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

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

// collectSingleCounter 收集单个累计值指标（Counter）
func (e *Exporter) collectSingleCounter(db *sql.DB, ch chan<- prometheus.Metric, name, help, query string) {
	var value float64
	if err := db.QueryRow(query).Scan(&value); err != nil {
		log.Printf("Error querying %s: %v", name, err)
		return
	}
	e.emitCounter(ch, name, help, nil, value)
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

// intToStr 简单的将整数型 float 转字符串（如 pid），避免额外依赖
func intToStr(v float64) string {
	if v == float64(int64(v)) {
		return int64ToStr(int64(v))
	}
	return "0"
}

// int64ToStr 将 int64 转为字符串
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
