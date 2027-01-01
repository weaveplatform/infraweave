package observe

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/shirou/gopsutil/v4/process"
	goruntime "go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.45.0/processconv"
)

// measureProcess registers what the Go runtime and the operating system say
// the process uses, under their semantic-convention names.
func measureProcess(provider metric.MeterProvider) error {
	if err := goruntime.Start(goruntime.WithMeterProvider(provider)); err != nil {
		return fmt.Errorf("go runtime: %w", err)
	}
	p, err := process.NewProcess(int32(os.Getpid())) //nolint:gosec // a process ID fits
	if err != nil {
		return fmt.Errorf("process: %w", err)
	}
	meter := provider.Meter("infraweave/process")
	memory, memoryErr := processconv.NewMemoryUsageObservable(meter)
	cpu, cpuErr := processconv.NewCPUTime(meter)
	if err := errors.Join(memoryErr, cpuErr); err != nil {
		return fmt.Errorf("process: %w", err)
	}
	user := metric.WithAttributes(cpu.AttrCPUMode(processconv.CPUModeUser))
	system := metric.WithAttributes(cpu.AttrCPUMode(processconv.CPUModeSystem))
	_, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		// A figure the system withholds is left out of the scrape, which
		// still answers with every other one.
		if m, err := p.MemoryInfoWithContext(ctx); err == nil {
			o.ObserveInt64(memory.Inst(), int64(m.RSS)) //nolint:gosec // resident memory fits
		}
		if t, err := p.TimesWithContext(ctx); err == nil {
			o.ObserveFloat64(cpu.Inst(), t.User, user)
			o.ObserveFloat64(cpu.Inst(), t.System, system)
		}
		return nil
	}, memory.Inst(), cpu.Inst())
	if err != nil {
		return fmt.Errorf("process: %w", err)
	}
	return nil
}
