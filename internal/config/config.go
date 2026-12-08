package config

import (
	"os"
	"strconv"

	_ "github.com/joho/godotenv/autoload"
)

const (
	envDBPath     = "DB_PATH"
	envServerPort = "SERVER_PORT"
)

const (
	defaultDBPath     = "quotes.db"
	defaultServerPort = 8080
)

type Config struct {
	opts Options
}

func NewConfig() *Config {
	opts := ReadOptionsFromEnv()
	return &Config{opts: opts}
}

func (c *Config) DBPath() string {
	return c.opts.DBPath
}

func (c *Config) ServerPort() int {
	return c.opts.ServerPort
}

type Options struct {
	DBPath     string
	ServerPort int
}

func ReadOptionsFromEnv() Options {
	return Options{
		DBPath:     getEnvString(envDBPath, defaultDBPath),
		ServerPort: getEnvInt(envServerPort, defaultServerPort),
	}
}

func getEnvString(key string, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intValue, err := strconv.Atoi(value); err == nil {
			return intValue
		}
	}
	return defaultValue
}
