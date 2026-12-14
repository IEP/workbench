package config

import "go.uber.org/fx"

// Module provides the configuration, read from the TOML file at path (see Load) and the environment,
// with its data directory created or checked (PrepareDataDir).
func Module(path string, useHome bool) fx.Option {
	return fx.Module("config", fx.Provide(func() (*Config, error) {
		c, err := Load(path, useHome)
		if err != nil {
			return nil, err
		}
		return c, PrepareDataDir(c.DataDir)
	}))
}
