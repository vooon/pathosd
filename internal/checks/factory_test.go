package checks

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vooon/pathosd/internal/config"
)

func TestNewChecker(t *testing.T) {
	tests := []struct {
		name            string
		cfg             *config.CheckConfig
		wantType        string
		wantErrContains string
	}{
		{
			name:     "http",
			cfg:      &config.CheckConfig{Type: "http", HTTP: &config.HTTPCheckConfig{}},
			wantType: "http",
		},
		{
			name:     "dns",
			cfg:      &config.CheckConfig{Type: "dns", DNS: &config.DNSCheckConfig{}},
			wantType: "dns",
		},
		{
			name:     "ping",
			cfg:      &config.CheckConfig{Type: "ping", Ping: &config.PingCheckConfig{}},
			wantType: "ping",
		},
		{
			name:     "udp",
			cfg:      &config.CheckConfig{Type: "udp", UDP: &config.UDPCheckConfig{Host: "127.0.0.1", Port: 514}},
			wantType: "udp",
		},
		{
			name:     "listen",
			cfg:      &config.CheckConfig{Type: "listen", Listen: &config.ListenCheckConfig{Proto: "udp", Host: "127.0.0.1", Port: 4739}},
			wantType: "listen",
		},
		{
			name:     "sql",
			cfg:      &config.CheckConfig{Type: "sql", SQL: &config.SQLCheckConfig{Driver: "mysql", Host: "127.0.0.1", Port: 3306, User: "u"}},
			wantType: "sql",
		},
		{
			name:     "kafka",
			cfg:      &config.CheckConfig{Type: "kafka", Kafka: &config.KafkaCheckConfig{Host: "127.0.0.1", Port: 9092}},
			wantType: "kafka",
		},
		{
			name:     "mongodb",
			cfg:      &config.CheckConfig{Type: "mongodb", MongoDB: &config.MongoDBCheckConfig{Host: "127.0.0.1", Port: 27017}},
			wantType: "mongodb",
		},
		{
			name:            "mongodb nil sub-config",
			cfg:             &config.CheckConfig{Type: "mongodb"},
			wantErrContains: "mongodb check config is nil",
		},
		{
			name:            "kafka nil sub-config",
			cfg:             &config.CheckConfig{Type: "kafka"},
			wantErrContains: "kafka check config is nil",
		},
		{
			name:            "sql nil sub-config",
			cfg:             &config.CheckConfig{Type: "sql"},
			wantErrContains: "sql check config is nil",
		},
		{
			name:            "listen nil sub-config",
			cfg:             &config.CheckConfig{Type: "listen"},
			wantErrContains: "listen check config is nil",
		},
		{
			name:            "unknown type",
			cfg:             &config.CheckConfig{Type: "unknown"},
			wantErrContains: `unsupported check type "unknown"`,
		},
		{
			name:            "http nil sub-config",
			cfg:             &config.CheckConfig{Type: "http"},
			wantErrContains: "http check config is nil",
		},
		{
			name:            "dns nil sub-config",
			cfg:             &config.CheckConfig{Type: "dns"},
			wantErrContains: "dns check config is nil",
		},
		{
			name:            "ping nil sub-config",
			cfg:             &config.CheckConfig{Type: "ping"},
			wantErrContains: "ping check config is nil",
		},
		{
			name:            "udp nil sub-config",
			cfg:             &config.CheckConfig{Type: "udp"},
			wantErrContains: "udp check config is nil",
		},
		{
			name:     "tcp",
			cfg:      &config.CheckConfig{Type: "tcp", TCP: &config.TCPCheckConfig{Host: "127.0.0.1", Port: 80}},
			wantType: "tcp",
		},
		{
			name:            "tcp nil sub-config",
			cfg:             &config.CheckConfig{Type: "tcp"},
			wantErrContains: "tcp check config is nil",
		},
		{
			name:     "grpc",
			cfg:      &config.CheckConfig{Type: "grpc", GRPC: &config.GRPCCheckConfig{Host: "127.0.0.1", Port: 9999}},
			wantType: "grpc",
		},
		{
			name:            "grpc nil sub-config",
			cfg:             &config.CheckConfig{Type: "grpc"},
			wantErrContains: "grpc check config is nil",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewChecker(tt.cfg)
			if tt.wantErrContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErrContains)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantType, c.Type())
		})
	}
}
