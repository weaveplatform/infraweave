package config

import (
	"strings"
	"testing"
	"time"
)

func TestUnitEventDeliverySettings(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if c.Events.Retention != 72*time.Hour || c.Events.Deliveries.Retention != 7*24*time.Hour {
		t.Fatalf("defaults %+v", c.Events)
	}
	file := writeFile(t, "events:\n  retention: 24h\n  deliveries:\n    retention: 120h\n")
	t.Setenv("INFRAWEAVE_EVENTS_DELIVERIES_RETENTION", "144h")
	c, err = loadArgs(t, "--config", file)
	if err != nil || c.Events.Retention != 24*time.Hour || c.Events.Deliveries.Retention != 144*time.Hour {
		t.Fatalf("load = %+v, %v", c, err)
	}
}

func TestUnitEventDeliverySettingsRefusals(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key": "events:\n  deliveries:\n    retentoin: 168h\n",
		"nonpositive": "events:\n  deliveries:\n    retention: 0s\n",
		"equal":       "events:\n  deliveries:\n    retention: 72h\n",
		"shorter":     "events:\n  deliveries:\n    retention: 48h\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadArgs(t, "--config", writeFile(t, body))
			if err == nil || !strings.Contains(err.Error(), "deliveries") {
				t.Fatalf("load = %v", err)
			}
		})
	}
}

func TestUnitWebhookDeliverySettings(t *testing.T) {
	t.Setenv("INFRAWEAVE_EVENTS_WEBHOOKS_TIMEOUT", "5s")
	c, err := loadArgs(t, "--config", writeFile(t, "events:\n  webhooks:\n    fips: true\n    blocked_cidrs: [10.0.0.0/8]\n"))
	if got := c.Events.Webhooks; err != nil || !got.FIPS || got.Timeout != 5*time.Second || got.MaxBody != 5<<20 || len(got.BlockedCIDRs) != 1 ||
		got.BlockedCIDRs[0] != "10.0.0.0/8" {
		t.Errorf("load = %+v, %v", c.Events.Webhooks, err)
	}
	if _, err := loadArgs(
		t,
		"--config",
		writeFile(t, "events:\n  webhooks:\n    blocked_cidrs: [everything]\n"),
	); err == nil ||
		!strings.Contains(err.Error(), "events.webhooks.blocked_cidrs") {
		t.Errorf("a range that is none: %v", err)
	}
}

func TestUnitStreamSettings(t *testing.T) {
	t.Setenv("INFRAWEAVE_EVENTS_STREAMS_BUFFER", "2048")
	c, err := loadArgs(t, "--config", writeFile(t, "events:\n  streams:\n    max_per_identity: 3\n"))
	if got := c.Events.Streams; err != nil || got.MaxPerIdentity != 3 || got.MaxPerReplica != 10_000 || got.Buffer != 2048 {
		t.Errorf("load = %+v, %v", c.Events.Streams, err)
	}
	if _, err := loadArgs(
		t,
		"--config",
		writeFile(t, "events:\n  streams:\n    max_per_replica: 0\n"),
	); err == nil ||
		!strings.Contains(err.Error(), "events.streams.max_per_replica") {
		t.Errorf("no stream at all: %v", err)
	}
}
