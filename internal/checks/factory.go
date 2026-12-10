package checks

import (
	"fmt"

	"github.com/vooon/pathosd/internal/config"
)

func NewChecker(cfg *config.CheckConfig) (Checker, error) {
	switch cfg.Type {
	case config.CheckTypeHTTP:
		if cfg.HTTP == nil {
			return nil, fmt.Errorf("http check config is nil")
		}
		return NewHTTPChecker(cfg.HTTP)
	case config.CheckTypeDNS:
		if cfg.DNS == nil {
			return nil, fmt.Errorf("dns check config is nil")
		}
		return NewDNSChecker(cfg.DNS), nil
	case config.CheckTypePing:
		if cfg.Ping == nil {
			return nil, fmt.Errorf("ping check config is nil")
		}
		return NewPingChecker(cfg.Ping), nil
	case config.CheckTypeUDP:
		if cfg.UDP == nil {
			return nil, fmt.Errorf("udp check config is nil")
		}
		return NewUDPChecker(cfg.UDP), nil
	case config.CheckTypeTCP:
		if cfg.TCP == nil {
			return nil, fmt.Errorf("tcp check config is nil")
		}
		return NewTCPChecker(cfg.TCP), nil
	case config.CheckTypeListen:
		if cfg.Listen == nil {
			return nil, fmt.Errorf("listen check config is nil")
		}
		return NewListenChecker(cfg.Listen), nil
	case config.CheckTypeSQL:
		if cfg.SQL == nil {
			return nil, fmt.Errorf("sql check config is nil")
		}
		return NewSQLChecker(cfg.SQL)
	case config.CheckTypeKafka:
		if cfg.Kafka == nil {
			return nil, fmt.Errorf("kafka check config is nil")
		}
		return NewKafkaChecker(cfg.Kafka)
	case config.CheckTypeMongoDB:
		if cfg.MongoDB == nil {
			return nil, fmt.Errorf("mongodb check config is nil")
		}
		return NewMongoDBChecker(cfg.MongoDB)
	case config.CheckTypeGRPC:
		if cfg.GRPC == nil {
			return nil, fmt.Errorf("grpc check config is nil")
		}
		return NewGRPCChecker(cfg.GRPC)
	default:
		return nil, fmt.Errorf("unsupported check type %q", cfg.Type)
	}
}
