package config

import (
	"gopkg.in/ini.v1"
	"goproxy/logger"
)

// Config 代理配置
type Config struct {
	LogLevel       string
	Port           string
	Target         string
	Protocol       string
	MaxConnections int
}

// Load 从配置文件加载配置
func Load(cfgFile string, log *logger.Logger) (*Config, error) {
	cfg, err := ini.Load(cfgFile)
	if err != nil {
		return nil, err
	}

	config := &Config{
		LogLevel:       cfg.Section("server").Key("log_level").MustString("INFO"),
		Port:           cfg.Section("server").Key("port").MustString("8080"),
		Target:         cfg.Section("server").Key("target").String(),
		Protocol:       cfg.Section("server").Key("protocol").String(),
		MaxConnections: cfg.Section("server").Key("max_connections").MustInt(1000),
	}

	// 验证配置
	if err := config.Validate(log); err != nil {
		return nil, err
	}

	log.Info("配置加载成功 - 端口: %s, 目标: %s, 协议: %s, 最大连接: %d, 日志级别: %s",
		config.Port, config.Target, config.Protocol, config.MaxConnections, config.LogLevel)

	return config, nil
}

// Validate 验证配置
func (c *Config) Validate(log *logger.Logger) error {
	if c.Target == "" {
		log.Fatal("配置错误: 目标服务器地址 (target) 不能为空")
	}
	if c.Protocol == "" {
		log.Fatal("配置错误: 协议类型 (protocol) 不能为空")
	}
	if c.Protocol != "http" && c.Protocol != "tcp" {
		log.Fatal("配置错误: 不支持的协议类型 '%s'，仅支持 'http' 或 'tcp'", c.Protocol)
	}
	if c.MaxConnections <= 0 {
		log.Fatal("配置错误: 最大连接数 (max_connections) 必须大于 0")
	}
	return nil
}
