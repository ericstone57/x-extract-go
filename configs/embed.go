package configs

import _ "embed"

// DefaultConfigYAML is the commented default configuration template shared
// between the repository reference file and first-run config generation.
//
//go:embed config.yaml
var DefaultConfigYAML []byte
