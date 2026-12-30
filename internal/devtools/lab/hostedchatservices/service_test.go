package hostedchatservices_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

type named struct {
	*service

	spec hostedchatservices.Spec
}

func (n named) Spec() hostedchatservices.Spec { return n.spec }

func TestUnitARegistryRefusesAServiceItCannotName(t *testing.T) {
	for name, specs := range map[string][]hostedchatservices.Spec{
		"no tag suffix": {{Name: "Talk"}},
		"no setting":    {{Name: "talk", Prerequisites: []hostedchatservices.Prerequisite{{Env: "LAB_TALK_TOKEN"}}}},
		"twice":         {{Name: "talk"}, {Name: "talk"}},
	} {
		services := make([]hostedchatservices.Service, len(specs))
		for i, spec := range specs {
			services[i] = named{spec: spec}
		}
		if _, err := hostedchatservices.NewRegistry(services...); !errors.Is(err, hostedchatservices.ErrService) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r := hostedchatservices.MustRegistry(named{spec: hostedchatservices.Spec{Name: "talk"}}, named{spec: hostedchatservices.Spec{Name: "shout"}})
	if !slices.Equal(r.Names(), []string{"talk", "shout"}) || len(r.Services()) != 2 {
		t.Errorf("Names = %v", r.Names())
	}
	defer func() {
		if recover() == nil {
			t.Error("a registry was made of a service without a name")
		}
	}()
	hostedchatservices.MustRegistry(named{})
}

// Terraform and Docker are handed neither the service's token nor its
// identifiers, and a wait ends with its run.
func TestUnitThePlatformsOwnServicesAndClock(t *testing.T) {
	t.Setenv("LAB_TALK_TOKEN", token)
	s := &waiting{service: &service{events: &[]string{}, refuses: map[string]bool{}}}
	p := hostedchatservices.New(hostedchatservices.Settings{Service: "talk"}, t.TempDir(), hostedchatservices.MustRegistry(s))
	t.Setenv("LAB_TALK_CHANNEL_ID", channel)
	if n, ok := p.Docker(&deployment.Chat{}).(interface {
		Name() capabilityprofile.Infrastructure
	}); !ok || n.Name() != capabilityprofile.InfrastructureHostedChatServices {
		t.Error("the run's Docker services are another platform's")
	}
	if _, err := p.Preflight(t.Context(), testinfrastructure.Run{}); !errors.Is(err, errRefused) || s.waited != nil {
		t.Errorf("a short wait = %v, then %v", s.waited, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Preflight(ctx, testinfrastructure.Run{}); !errors.Is(s.waited, context.Canceled) {
		t.Errorf("a wait of a stopped run = %v, then %v", s.waited, err)
	}
}

// waiting is a service that waits before it refuses a run.
type waiting struct {
	*service

	waited error
}

func (w *waiting) Check(ctx context.Context, h hostedchatservices.Host) (hostedchatservices.Target, error) {
	d := time.Nanosecond
	if ctx.Err() != nil {
		d = time.Hour
	}
	w.waited = h.Wait(ctx, d)
	if h.Now().IsZero() || h.Client == nil {
		return hostedchatservices.Target{}, nil
	}
	return hostedchatservices.Target{}, errRefused
}
