package organization

import (
	"errors"
	"testing"
	"time"
)

func TestUnitSessionLimits(t *testing.T) {
	o := Organization{SessionMaxAge: 2 * time.Hour}
	if maxAge, idle := o.SessionLimits(12*time.Hour, time.Hour); maxAge != 2*time.Hour || idle != time.Hour {
		t.Errorf("an organization's shorter max age = %v, %v", maxAge, idle)
	}
	o = Organization{SessionMaxAge: 24 * time.Hour, SessionIdleTimeout: 10 * time.Minute}
	if maxAge, idle := o.SessionLimits(12*time.Hour, time.Hour); maxAge != 12*time.Hour || idle != 10*time.Minute {
		t.Errorf("an organization's longer max age = %v, %v", maxAge, idle)
	}
}

func TestUnitCheckSessionLimit(t *testing.T) {
	if err := CheckSessionLimit("sessionMaxAge", time.Hour, time.Hour); err != nil {
		t.Errorf("the installation's limit = %v", err)
	}
	for v, reason := range map[time.Duration]string{
		0:               "is not a positive number of seconds",
		-time.Second:    "is not a positive number of seconds",
		time.Hour + 1e9: "is longer than the installation's 3600 seconds",
	} {
		err := CheckSessionLimit("sessionMaxAge", v, time.Hour)
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Field != "sessionMaxAge" || fe.Reason != reason || !errors.Is(err, ErrInvalid) {
			t.Errorf("CheckSessionLimit(%v) = %v, want %s", v, err, reason)
		}
	}
}
