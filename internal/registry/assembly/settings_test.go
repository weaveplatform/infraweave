package assembly

import (
	"errors"
	"strings"
	"testing"
)

// TestUnitSettingsValidateDownloadMode checks that the default settings
// are valid, that proxy is, and that any other download mode is refused
// naming its key and the two modes.
//
// ref: decision 0014 § "Signed file URLs"
func TestUnitSettingsValidateDownloadMode(t *testing.T) {
	if err := DefaultSettings().Validate(); err != nil {
		t.Fatalf("the default settings: %v", err)
	}
	s := DefaultSettings()
	s.Download.Mode = "proxy"
	if err := s.Validate(); err != nil {
		t.Errorf("proxy mode: %v", err)
	}
	for _, mode := range []string{"", "direct", "Proxy"} {
		s.Download.Mode = mode
		err := s.Validate()
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "registry.download.mode") ||
			!strings.Contains(err.Error(), "presigned") || !strings.Contains(err.Error(), "proxy") {
			t.Errorf("download mode %q: %v", mode, err)
		}
	}
}
