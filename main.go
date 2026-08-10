package main

import (
	"flag"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	var (
		listenAddress = flag.String("web.listen-address", ":9300", "Address to listen on for web interface and metrics.")
		metricsPath   = flag.String("web.telemetry-path", "/metrics", "Path under which to expose metrics.")
		dsn           = flag.String("kingbase.dsn", "", "KingbaseES DSN (required).")
	)
	flag.Parse()
	if *dsn == "" {
		log.Fatal("kingbase.dsn is required")
	}
	if !strings.HasPrefix(*metricsPath, "/") {
		log.Fatal("web.telemetry-path must start with '/'")
	}

	log.Printf("Starting KingBase8 Exporter on %s", *listenAddress)

	exporter := NewExporter(*dsn)
	prometheus.MustRegister(exporter)

	http.Handle(*metricsPath, promhttp.Handler())
	if *metricsPath != "/" {
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html>
			<head><title>KingBase8 Exporter</title></head>
			<body>
			<h1>KingBase8 Exporter</h1>
			<p><a href='` + *metricsPath + `'>Metrics</a></p>
			</body>
			</html>`))
		})
	}

	server := &http.Server{
		Addr:              *listenAddress,
		Handler:           http.DefaultServeMux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
