package vcslive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// NativeCommentFile holds the comment a scenario posted and when the provider
// stamped it, so the notification history can be read against it.
const NativeCommentFile = "native-comment.json"

// NativeCommentRecord is NativeCommentFile's content. CreatedAt is omitted when
// the provider returned no creation time.
type NativeCommentRecord struct {
	Marker    string     `json:"marker"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
}

// WriteNativeComment writes the posted comment's marker and creation time
// into dir.
func WriteNativeComment(dir, marker string, created time.Time) error {
	record := NativeCommentRecord{Marker: marker}
	if !created.IsZero() {
		record.CreatedAt = &created
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode %s", ErrHook, NativeCommentFile)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: create evidence directory", ErrHook)
	}
	if err := os.WriteFile(filepath.Join(dir, NativeCommentFile), append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: write %s", ErrHook, NativeCommentFile)
	}
	return nil
}
