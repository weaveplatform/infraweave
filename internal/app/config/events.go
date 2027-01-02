package config

import (
	"errors"
	"fmt"
	"time"

	eventsdomain "github.com/weaveplatform/infraweave/internal/events"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

// EventsSettings composes the platform outbox's events.retention with the
// events domain's own settings, all under events.
type EventsSettings struct {
	Retention     time.Duration                `mapstructure:"retention"`
	Deliveries    eventsdomain.Settings        `mapstructure:"deliveries"`
	WorkerUsage   eventsdomain.UsageSettings   `mapstructure:"worker_usage"`
	Notifications eventsdomain.InboxSettings   `mapstructure:"notifications"`
	Webhooks      eventsdomain.WebhookSettings `mapstructure:"webhooks"`
	Streams       eventsdomain.StreamSettings  `mapstructure:"streams"`
}

func defaultEventsSettings() EventsSettings {
	return EventsSettings{
		Retention:     outbox.Defaults().Retention,
		Deliveries:    eventsdomain.Defaults(),
		WorkerUsage:   eventsdomain.DefaultUsage(),
		Notifications: eventsdomain.DefaultInbox(),
		Webhooks:      eventsdomain.DefaultWebhooks(),
		Streams:       eventsdomain.DefaultStreams(),
	}
}

// Validate retains fan-out identity longer than an event can be replayed.
func (s EventsSettings) Validate() error {
	var bounds error
	if s.Deliveries.Retention <= s.Retention {
		bounds = fmt.Errorf("%w: events.deliveries.retention must exceed events.retention", eventsdomain.ErrConfig)
	}
	return errors.Join(
		outbox.Config{Retention: s.Retention}.Validate(),
		s.Deliveries.Validate(),
		s.WorkerUsage.Validate(),
		s.Notifications.Validate(),
		s.Webhooks.Validate(),
		s.Streams.Validate(),
		bounds,
	)
}
