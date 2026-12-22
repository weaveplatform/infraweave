package assembly

import "fmt"

// RuntimeSettings are runs.runtime_config and runs.source, separate from
// run's scheduling and liveness settings. UnknownKeys is warn or reject,
// defaulting to warn. MaxArchiveSize bounds the bytes of the archive the
// server builds of a run's source, counted before compression.
type RuntimeSettings struct {
	RuntimeConfig struct {
		UnknownKeys string `mapstructure:"unknown_keys"`
	} `mapstructure:"runtime_config"`
	Source struct {
		MaxArchiveSize int64 `mapstructure:"max_archive_size"`
	} `mapstructure:"source"`
}

// DefaultRuntimeSettings report unknown repository configuration keys and
// bound a run's source archive at 2 GiB.
func DefaultRuntimeSettings() RuntimeSettings {
	var s RuntimeSettings
	s.RuntimeConfig.UnknownKeys = "warn"
	s.Source.MaxArchiveSize = 2 << 30
	return s
}

// Validate refuses a policy that could silently skip the operator's intent,
// and a source bound that admits no archive.
func (s RuntimeSettings) Validate() error {
	if v := s.RuntimeConfig.UnknownKeys; v != "warn" && v != "reject" {
		return fmt.Errorf("%w: runs.runtime_config.unknown_keys must be warn or reject", ErrConfig)
	}
	if s.Source.MaxArchiveSize <= 0 {
		return fmt.Errorf("%w: runs.source.max_archive_size must be positive", ErrConfig)
	}
	return nil
}
