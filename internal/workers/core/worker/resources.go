package worker

import (
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Resources are what a worker's host uses, as its launcher reads them.
type Resources struct {
	// CPUUtilization is the share of the available CPUs in use, 0 to 1.
	CPUUtilization          float64
	MemoryUsed, MemoryTotal int64
	// DiskUsed and DiskTotal are of the file system that holds the
	// launcher's cache directory.
	DiskUsed, DiskTotal int64
	// At is when the poll that carried them was answered.
	At time.Time
}

// check refuses a use above its total, which the protocol's schema cannot
// say. It holds each figure alone to its range.
func (r Resources) check() error {
	const detail = "The poll reports more in use than there is."
	var errs []kernel.FieldError
	for _, f := range []struct {
		pointer     string
		used, total int64
	}{
		{"/resources/memoryUsedBytes", r.MemoryUsed, r.MemoryTotal},
		{"/resources/diskUsedBytes", r.DiskUsed, r.DiskTotal},
	} {
		if f.used > f.total {
			errs = append(errs, kernel.FieldError{Pointer: f.pointer, Reason: kernel.ReasonRule, Message: "At most its total."})
		}
	}
	if len(errs) > 0 {
		return &kernel.Invalid{Detail: detail, Errors: errs}
	}
	return nil
}

// Heartbeat is what a poll tells of its worker: whether it is busy, its
// launcher's version, empty to keep the stored one, and its resources, nil to
// keep the last reported.
type Heartbeat struct {
	Busy      bool
	Version   string
	Resources *Resources
}
