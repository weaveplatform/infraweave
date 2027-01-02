package model

import (
	"testing"
)

// TestUnitWorkspaceView checks the derived fields a workspace answers:
// the default workspace's name, and lockedBy, absent while the workspace
// is free or its holding run names no one.
//
// ref: decision 0010 § "Storage"
func TestUnitWorkspaceView(t *testing.T) {
	for _, tc := range []struct {
		w           Workspace
		name, by    string
		hasLockedBy bool
	}{
		{w: Workspace{}, name: DefaultName},
		{
			w: Workspace{Name: "blue", Locked: true, TriggeredBy: "alice"}, name: "blue", by: "alice",
			hasLockedBy: true,
		},
		{w: Workspace{Name: "blue", TriggeredBy: "alice"}, name: "blue"},
		{w: Workspace{Locked: true}, name: DefaultName},
	} {
		got := tc.w.LockedBy()
		if tc.w.DisplayName() != tc.name || (got != nil) != tc.hasLockedBy ||
			(got != nil && *got != tc.by) {
			t.Errorf("%+v answers %q locked by %v", tc.w, tc.w.DisplayName(), got)
		}
	}
}
