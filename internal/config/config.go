// Package config loads runtime configuration from YAML + environment overrides.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level settings structure used by every agent binary.
type Config struct {
	NatsURL           string        `yaml:"nats_url"`
	LogLevel          string        `yaml:"log_level"`
	MetricsAddr       string        `yaml:"metrics_addr"`
	SupervisorAddr    string        `yaml:"supervisor_addr"`
	RuntimeSinkAddr   string        `yaml:"runtime_sink_addr"`
	CorrelationWindow time.Duration `yaml:"correlation_window"`
	PlaybookPath      string        `yaml:"playbook_path"`
	KubeConfigPath    string        `yaml:"kubeconfig_path"`
	InCluster         bool          `yaml:"in_cluster"`
	DryRun            bool          `yaml:"dry_run"`
}

// Default returns sensible defaults suitable for kind-based demos.
func Default() Config {
	return Config{
		NatsURL:           "nats://nats.mas-system:4222",
		LogLevel:          "info",
		MetricsAddr:       ":9090",
		SupervisorAddr:    ":8080",
		RuntimeSinkAddr:   ":8081",
		CorrelationWindow: 30 * time.Second,
		PlaybookPath:      "/etc/k8s-mas/playbook.yaml",
		KubeConfigPath:    "",
		InCluster:         true,
		DryRun:            false,
	}
}

// Load merges a YAML file with env-var overrides.
// Env vars take the form K8S_MAS_<FIELD_NAME> in upper snake case.
func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return cfg, fmt.Errorf("read config: %w", err)
		}
		if err == nil {
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return cfg, fmt.Errorf("parse config: %w", err)
			}
		}
	}
	envOverride(&cfg)
	return cfg, nil
}

func envOverride(c *Config) {
	if v := os.Getenv("K8S_MAS_NATS_URL"); v != "" {
		c.NatsURL = v
	}
	if v := os.Getenv("K8S_MAS_LOG_LEVEL"); v != "" {
		c.LogLevel = v
	}
	if v := os.Getenv("K8S_MAS_METRICS_ADDR"); v != "" {
		c.MetricsAddr = v
	}
	if v := os.Getenv("K8S_MAS_SUPERVISOR_ADDR"); v != "" {
		c.SupervisorAddr = v
	}
	if v := os.Getenv("K8S_MAS_RUNTIME_SINK_ADDR"); v != "" {
		c.RuntimeSinkAddr = v
	}
	if v := os.Getenv("K8S_MAS_PLAYBOOK_PATH"); v != "" {
		c.PlaybookPath = v
	}
	if v := os.Getenv("K8S_MAS_KUBECONFIG"); v != "" {
		c.KubeConfigPath = v
	}
	if v := os.Getenv("K8S_MAS_IN_CLUSTER"); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			c.InCluster = b
		}
	}
	if v := os.Getenv("K8S_MAS_DRY_RUN"); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			c.DryRun = b
		}
	}
	if v := os.Getenv("K8S_MAS_CORRELATION_WINDOW"); v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			c.CorrelationWindow = d
		}
	}
}
