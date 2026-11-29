package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net"
	"net/http"
	"time"
)

const TelemetryPath = "/telemetry"

type telemetry struct {
	Temperature float64   `json:"temperature"`
	Humidity    float64   `json:"humidity"`
	Running     bool      `json:"running"`
	Timestamp   time.Time `json:"timestamp"`
}

func sample(at, start time.Time) telemetry {
	seconds := at.Sub(start).Seconds()
	return telemetry{
		Temperature: math.Round((28+6*math.Sin(seconds/12))*10) / 10,
		Humidity:    math.Round((55+9*math.Cos(seconds/17))*10) / 10,
		Running:     math.Mod(seconds, 45) < 30,
		Timestamp:   at.UTC(),
	}
}

func telemetryHandler(start time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+TelemetryPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(sample(time.Now(), start)); err != nil {
			log.Printf("返回模拟数据失败: %v", err)
		}
	})
	return mux
}

func serveHTTP(ctx context.Context, listener net.Listener, ready func()) error {
	srv := &http.Server{
		Handler:           telemetryHandler(time.Now()),
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	log.Printf("HTTP http://%s%s", listener.Addr(), TelemetryPath)
	ready()
	err := srv.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
