package worker

import (
	"strconv"
	"strings"
)

// VersionStatus is how a launcher's version stands to the server's.
//
// ref: decision 0017 § "Workers"
type VersionStatus string

// The statuses of a launcher's version: the server's minor version or a newer
// one; the one before it; and an older one, or one that is no release.
const (
	VersionCurrent     VersionStatus = "CURRENT"
	VersionBehind      VersionStatus = "BEHIND"
	VersionUnsupported VersionStatus = "UNSUPPORTED"
)

// Release is the minor version of a server. Known is false for a server that
// is no release, such as a devel build, to which every launcher is current.
type Release struct {
	Major, Minor int
	Known        bool
}

// ParseRelease is version's release, with or without a leading v.
func ParseRelease(version string) Release {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(parts) < 2 {
		return Release{}
	}
	major, errMajor := strconv.ParseUint(parts[0], 10, 31)
	minor, errMinor := strconv.ParseUint(parts[1], 10, 31)
	if errMajor != nil || errMinor != nil {
		return Release{}
	}
	return Release{Major: int(major), Minor: int(minor), Known: true} //nolint:gosec // 31 bits
}

// Status is how the version of a launcher stands to the server r.
func (r Release) Status(version string) VersionStatus {
	if !r.Known {
		return VersionCurrent
	}
	l := ParseRelease(version)
	switch {
	case !l.Known:
		return VersionUnsupported
	case l.Major > r.Major || l.Major == r.Major && l.Minor >= r.Minor:
		return VersionCurrent
	case l.Major == r.Major && l.Minor == r.Minor-1:
		return VersionBehind
	}
	return VersionUnsupported
}

// VersionStatus is how the version of a launcher stands to this server's.
func (s *Service) VersionStatus(version string) VersionStatus { return s.release.Status(version) }
