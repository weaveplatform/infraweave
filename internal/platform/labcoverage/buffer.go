package labcoverage

import (
	"bytes"
	"fmt"
)

// Buffer holds a Kubernetes exec response within the snapshot size limit.
type Buffer struct{ data bytes.Buffer }

func (b *Buffer) Write(p []byte) (int, error) {
	if len(p) > MaximumSnapshotBytes-b.data.Len() {
		return 0, fmt.Errorf("%w: coverage exceeds the snapshot size limit", errArchive)
	}
	_, _ = b.data.Write(p) // bytes.Buffer.Write always accepts the whole slice.
	return len(p), nil
}

func (b *Buffer) Read(p []byte) (int, error) {
	return b.data.Read(p) //nolint:wrapcheck // preserve io.Reader's EOF
}
