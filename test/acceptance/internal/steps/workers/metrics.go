package workers

import (
	"bytes"
	"context"
	"fmt"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// registerMetrics registers the steps that scrape a launcher.
//
// ref: decision 0017 § "Workers"
func (l *launcherSteps) registerMetrics(sc *godog.ScenarioContext) {
	sc.Step(`^the launchers started from now on send their metrics and logs to "([^"]*)"$`,
		func(collector string) { l.telemetry = l.w.Resolve(collector) })
	harness.ProcessOnly(sc, `^the launcher "(\w+)" logged "([^"]+)"$`, l.logged)
	harness.ProcessOnly(sc, `^a scrape of the launcher "(\w+)" eventually shows ["']([^']+?)["'](?: at (\d+))?$`,
		func(ctx context.Context, name, series, want string) error {
			return harness.Shown(ctx, l.scrape(name), l.w.Resolve(series), "at "+want, harness.At(want))
		})
	harness.ProcessOnly(sc, `^a scrape of the launcher "(\w+)" eventually shows ["']([^']+?)["'] above 0$`,
		func(ctx context.Context, name, series string) error {
			return harness.Shown(ctx, l.scrape(name), l.w.Resolve(series), "above 0", func(v float64) bool { return v > 0 })
		})
	harness.ProcessOnly(sc, `^no label of the launcher "(\w+)"'s scrape but worker_pool_id holds an ID$`,
		func(ctx context.Context, name string) error {
			got, err := l.scrape(name)(ctx)
			if err != nil {
				return err
			}
			return got.Bounded()
		})
	harness.ProcessOnly(sc, `^the run "(\w+)"'s container is held to (\d+) MiB of memory$`, l.limit)
}

func (l *launcherSteps) scrape(name string) func(context.Context) (harness.Series, error) {
	return func(ctx context.Context) (harness.Series, error) {
		ln, ok := l.launchers[name]
		if !ok {
			return nil, fmt.Errorf("%w: no launcher %q", harness.ErrStep, name)
		}
		return harness.Scrape(ctx, ln.srv.Admin, "/metrics")
	}
}

func (l *launcherSteps) logged(name, message string) error {
	ln, ok := l.launchers[name]
	if !ok || !bytes.Contains(ln.srv.Stdout(), []byte(`"msg":"`+message+`"`)) {
		return fmt.Errorf("%w: the launcher %q logged no %q", harness.ErrStep, name, message)
	}
	return nil
}

func (l *launcherSteps) limit(ctx context.Context, run string, mib int64) error {
	host, err := l.w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	return host.LimitMemory(ctx, l.w.IDs[run], mib<<20)
}

// registerMetrics registers the steps that scrape the controller that leads.
func (c *controllerSteps) registerMetrics(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^a scrape of the leading worker controller eventually shows ["']([^']+?)["'](?: at (\d+))?$`,
		func(ctx context.Context, series, want string) error {
			return harness.Shown(ctx, c.scrape, c.w.Resolve(series), "at "+want, harness.At(want))
		})
	harness.ProcessOnly(sc, `^no label of the leading worker controller's scrape but worker_pool_id holds an ID$`,
		func(ctx context.Context) error {
			got, err := c.scrape(ctx)
			if err != nil {
				return err
			}
			return got.Bounded()
		})
}

func (c *controllerSteps) scrape(ctx context.Context) (harness.Series, error) {
	srv, err := c.leader(ctx)
	if err != nil {
		return nil, err
	}
	return harness.Scrape(ctx, srv.Admin, "/metrics")
}
