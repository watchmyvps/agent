package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFileAndEnvOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.conf")
	content := "# comentario\nWATCHMYVPS_ENDPOINT=\"https://api.example.com/\"\nWATCHMYVPS_TOKEN=wmv_file\nWATCHMYVPS_INTERVAL=30\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WATCHMYVPS_TOKEN", "wmv_env")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != "https://api.example.com" || cfg.Token != "wmv_env" || cfg.Interval != 30*time.Second {
		t.Fatalf("config inesperada: %+v", cfg)
	}
}

func TestLoadValidation(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.conf")
	cases := map[string]map[string]string{
		"sin endpoint":       {"WATCHMYVPS_TOKEN": "wmv_x"},
		"endpoint inválido":  {"WATCHMYVPS_ENDPOINT": "ftp://x", "WATCHMYVPS_TOKEN": "wmv_x"},
		"token inválido":     {"WATCHMYVPS_ENDPOINT": "https://x.com", "WATCHMYVPS_TOKEN": "abc"},
		"intervalo muy bajo": {"WATCHMYVPS_ENDPOINT": "https://x.com", "WATCHMYVPS_TOKEN": "wmv_x", "WATCHMYVPS_INTERVAL": "2"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			for _, key := range keys {
				t.Setenv(key, env[key])
			}
			if _, err := Load(missing); err == nil {
				t.Fatal("se esperaba error")
			}
		})
	}
}
