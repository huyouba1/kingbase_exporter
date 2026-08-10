package main

import (
	"database/sql"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

// =========================================================================
// 3. 数据库/表空间大小（pg_database_size / pg_tablespace_size）
// =========================================================================

func (e *Exporter) collectSizeMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	clusterSize := e.collectDatabaseSizes(db, ch)
	e.collectTablespaceMetrics(db, ch)

	e.emitGauge(ch, "kingbase_cluster_size_bytes",
		"Total size in bytes of databases visible to the monitoring account.", nil, clusterSize)
}

func (e *Exporter) collectDatabaseSizes(db *sql.DB, ch chan<- prometheus.Metric) float64 {
	query := `
		SELECT datname
		FROM sys_database
		WHERE datallowconn = true
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying database sizes: %v", err)
		return 0
	}

	var databaseNames []string
	for rows.Next() {
		var datname string
		if err := rows.Scan(&datname); err != nil {
			log.Printf("Error scanning database name: %v", err)
			continue
		}
		databaseNames = append(databaseNames, datname)
	}
	if err := rows.Err(); err != nil {
		log.Printf("Error iterating database names: %v", err)
	}
	_ = rows.Close()

	var clusterSize float64
	for _, datname := range databaseNames {
		var size float64
		if err := db.QueryRow("SELECT pg_database_size($1)::float", datname).Scan(&size); err != nil {
			log.Printf("Info: skipping database size for %s: %v", datname, err)
			continue
		}
		clusterSize += size
		e.emitGauge(ch, "kingbase_database_size_bytes",
			"Size in bytes of each database.", []string{"datname"}, size, datname)
	}
	return clusterSize
}

func (e *Exporter) collectTablespaceMetrics(db *sql.DB, ch chan<- prometheus.Metric) {
	query := `
		SELECT spcname
		FROM sys_tablespace
	`
	rows, err := db.Query(query)
	if err != nil {
		log.Printf("Error querying tablespace sizes: %v", err)
		return
	}

	var tablespaceNames []string
	for rows.Next() {
		var spcname string
		if err := rows.Scan(&spcname); err != nil {
			log.Printf("Error scanning tablespace name: %v", err)
			continue
		}
		tablespaceNames = append(tablespaceNames, spcname)
	}
	if err := rows.Err(); err != nil {
		log.Printf("Error iterating tablespace names: %v", err)
	}
	_ = rows.Close()

	for _, spcname := range tablespaceNames {
		var size float64
		if err := db.QueryRow("SELECT pg_tablespace_size($1)::float", spcname).Scan(&size); err != nil {
			log.Printf("Info: skipping tablespace size for %s: %v", spcname, err)
			continue
		}
		e.emitGauge(ch, "kingbase_tablespace_size_bytes",
			"Size in bytes of each tablespace.", []string{"tablespace"}, size, spcname)
	}
}
