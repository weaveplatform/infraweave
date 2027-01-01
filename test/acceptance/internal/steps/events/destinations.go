package events

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// registerCollected binds what a receiver that is an OpenTelemetry collector
// was sent.
func registerCollected(sc *godog.ScenarioContext, s *deliveries) {
	harness.ProcessOnly(sc, `^the receiver "(\w+)" refuses what it is sent with (\d+) and "([^"]+)"$`, func(name string, status int, says string) {
		s.receivers[name].answers(answer{status: status, says: says})
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" has eventually collected the batches "([^"]*)"$`, s.collected)
	harness.ProcessOnly(sc, `^the last record the receiver "(\w+)" collected has ([\w.]+) "([^"]*)"$`, s.recorded)
	harness.ProcessOnly(
		sc,
		`^token "(\w+)" eventually reads the destination "(\w+)" paused as "(\w+)" after the status (\d+), through ([AB])$`,
		func(ctx context.Context, token, name, reason string, status int32, replica string) error {
			return deps.Eventually(ctx, "the destination to be paused", func(ctx context.Context) (bool, error) {
				var all []api.AuditTrailDestination
				if err := read(ctx, s.w, token, replica, "/api/v1/audit-trail-destinations", &all); err != nil {
					return false, err
				}
				for _, d := range all {
					if d.Id == s.w.IDs[name] && d.State == api.AuditTrailDestinationStatePAUSED && d.PauseReason != nil && d.PauseError != nil && d.PauseError.HttpStatus != nil {
						return string(*d.PauseReason) == reason && *d.PauseError.HttpStatus == status, nil
					}
				}
				return false, nil
			})
		},
	)
}

// collected compares every request's records, by what they name: a test, the
// name an entry's request gave, or else its action.
func (s *deliveries) collected(ctx context.Context, name, want string) error {
	var got []string
	if err := deps.Eventually(ctx, "the collected audit entries", func(context.Context) (bool, error) {
		got = got[:0]
		for _, r := range s.receivers[name].requests() {
			records, err := exported(r)
			if err != nil {
				return false, fmt.Errorf("%w: %w", deps.ErrPermanent, err)
			}
			var batch []string
			for _, fields := range records {
				switch {
				case fields["test"] != "":
					batch = append(batch, "test")
				case fields["data.name"] != "":
					batch = append(batch, fields["data.name"])
				default:
					batch = append(batch, fields["action"])
				}
			}
			got = append(got, strings.Join(batch, ","))
		}
		return strings.Join(got, ";") == want, nil
	}); err != nil {
		return fmt.Errorf("%w; it collected %q", err, strings.Join(got, ";"))
	}
	return nil
}

func (s *deliveries) recorded(name, field, want string) error {
	got := s.receivers[name].requests()
	if len(got) == 0 {
		return fmt.Errorf("%w: it collected nothing", harness.ErrStep)
	}
	records, err := exported(got[len(got)-1])
	if err != nil {
		return err
	}
	if last := records[len(records)-1]; last[field] != want {
		return fmt.Errorf("%w: the record is %v", harness.ErrStep, last)
	}
	return nil
}

// exported are the texts in the body of each record of r by their path, with
// "test" for a record that is marked as one.
func exported(r received) ([]map[string]string, error) {
	var in collector.ExportLogsServiceRequest
	if kind := r.header.Get("Content-Type"); kind != "application/x-protobuf" {
		return nil, fmt.Errorf("%w: the export is %q", harness.ErrStep, kind)
	}
	if err := proto.Unmarshal(r.body, &in); err != nil {
		return nil, fmt.Errorf("%w: decode an export: %w", harness.ErrStep, err)
	}
	var out []map[string]string
	for _, resource := range in.GetResourceLogs() {
		for _, scope := range resource.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				fields := map[string]string{}
				flatten(fields, "", record.GetBody())
				for _, a := range record.GetAttributes() {
					if a.GetKey() == "infraweave.audit.test" && a.GetValue().GetBoolValue() {
						fields["test"] = "true"
					}
				}
				out = append(out, fields)
			}
		}
	}
	return out, nil
}

func flatten(into map[string]string, at string, v *common.AnyValue) {
	if list := v.GetKvlistValue(); list != nil {
		for _, e := range list.GetValues() {
			flatten(into, strings.TrimPrefix(at+"."+e.GetKey(), "."), e.GetValue())
		}
		return
	}
	into[at] = v.GetStringValue()
}
