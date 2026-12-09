// Package config lee la configuración del agente desde /etc/watchmyvps/agent.conf y variables de entorno.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Endpoint string
	Token    string
	Interval time.Duration
}

var keys = []string{"WATCHMYVPS_ENDPOINT", "WATCHMYVPS_TOKEN", "WATCHMYVPS_INTERVAL"}

// Load lee el archivo KEY=VALUE (si existe) y luego las variables de entorno, que tienen prioridad.
func Load(path string) (Config, error) {
	values := map[string]string{}
	if path != "" {
		if err := readKeyValueFile(path, values); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("couldn't read %s: %w", path, err)
		}
	}
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			values[key] = value
		}
	}

	cfg := Config{
		Endpoint: strings.TrimRight(values["WATCHMYVPS_ENDPOINT"], "/"),
		Token:    values["WATCHMYVPS_TOKEN"],
		Interval: 60 * time.Second,
	}
	if raw := values["WATCHMYVPS_INTERVAL"]; raw != "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds < 10 || seconds > 3600 {
			return Config{}, errors.New("WATCHMYVPS_INTERVAL must be a number of seconds between 10 and 3600")
		}
		cfg.Interval = time.Duration(seconds) * time.Second
	}
	endpoint, err := url.Parse(cfg.Endpoint)
	if cfg.Endpoint == "" || err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" {
		return Config{}, errors.New("WATCHMYVPS_ENDPOINT must be an http(s) URL, for example https://app.watchmyvps.com")
	}
	if !strings.HasPrefix(cfg.Token, "wmv_") {
		return Config{}, errors.New("missing WATCHMYVPS_TOKEN (it starts with wmv_)")
	}
	return cfg, nil
}

func readKeyValueFile(path string, values map[string]string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return scanner.Err()
}
