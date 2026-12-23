// watchmyvps-agent lee métricas del servidor cada minuto y las envía a WatchMyVPS.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/watchmyvps/agent/internal/collector"
	"github.com/watchmyvps/agent/internal/config"
	"github.com/watchmyvps/agent/internal/sender"
)

// Se reemplaza al compilar: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	configPath := flag.String("config", "/etc/watchmyvps/agent.conf", "KEY=VALUE configuration file")
	once := flag.Bool("once", false, "prints one reading as JSON and exits (sends nothing)")
	check := flag.Bool("check", false, "sends a test reading and exits (to validate the installation)")
	showVersion := flag.Bool("version", false, "prints the version")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	metrics := collector.New("/proc", "/sys/fs/cgroup", "/run/systemd/sessions", version)

	switch {
	case *showVersion:
		fmt.Println(version)
	case *once:
		printOnce(metrics)
	default:
		cfg, err := config.Load(*configPath)
		if err != nil {
			logger.Error("invalid configuration", "error", err)
			os.Exit(2)
		}
		client := sender.New(cfg.Endpoint, cfg.Token, "watchmyvps-agent/"+version)
		if *check {
			runCheck(metrics, client, cfg)
			return
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		run(ctx, logger, metrics, client, cfg)
	}
}

func printOnce(metrics *collector.Collector) {
	payload, err := metrics.Collect(time.Minute)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(payload)
}

func runCheck(metrics *collector.Collector, client *sender.Sender, cfg config.Config) {
	payload, err := metrics.Collect(cfg.Interval)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err = client.Send(ctx, payload)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗ Couldn't connect to WatchMyVPS:", err)
		os.Exit(1)
	}
	fmt.Println("✓ Connected. Your server now shows up in the dashboard.")
}

// run envía una lectura por intervalo hasta recibir SIGTERM. Solo loguea cambios de estado para no llenar el journal.
func run(ctx context.Context, logger *slog.Logger, metrics *collector.Collector, client *sender.Sender, cfg config.Config) {
	if err := metrics.Prime(); err != nil {
		logger.Error("couldn't read /proc", "error", err)
		os.Exit(1)
	}
	if strings.HasPrefix(cfg.Endpoint, "http://") {
		logger.Warn("the endpoint doesn't use HTTPS: the token travels unencrypted", "endpoint", cfg.Endpoint)
	}
	logger.Info("agent started", "version", version, "endpoint", cfg.Endpoint, "interval", cfg.Interval)

	// El primer envío sale a los 5 s para que el panel muestre datos enseguida.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	// Una sesión de SSH puede durar segundos: se mira más seguido de lo que se envía.
	sshTicker := time.NewTicker(5 * time.Second)
	defer sshTicker.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			logger.Info("agent stopped")
			return
		case <-sshTicker.C:
			metrics.WatchSSH()
		case <-timer.C:
			timer.Reset(cfg.Interval)
			payload, err := metrics.Collect(cfg.Interval)
			if err == nil {
				sendCtx, cancel := context.WithTimeout(ctx, cfg.Interval-time.Second)
				err = client.Send(sendCtx, payload)
				cancel()
			}
			if err == nil {
				metrics.Delivered()
			}
			var responseErr *sender.ResponseError
			// 429: el backend ya tiene un dato reciente (el de -check al instalar, o un reinicio del agente). No es una falla.
			if errors.As(err, &responseErr) && responseErr.Status == 429 {
				continue
			}
			switch {
			case err != nil && !failing:
				failing = true
				if errors.As(err, &responseErr) && responseErr.Status == 401 {
					logger.Error("the backend rejected the token; check WATCHMYVPS_TOKEN", "error", err)
				} else {
					logger.Warn("couldn't send, retrying on the next interval", "error", err)
				}
			case err == nil && failing:
				failing = false
				logger.Info("sending again")
			}
		}
	}
}
