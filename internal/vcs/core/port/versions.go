package port

import "strings"

// CompareVersions orders names as versions: runs of digits by their value
// and everything else by its bytes, so v1.10.0 follows v1.9.0. A
// pre-release, such as v1.0.0-rc.1, precedes the release it leads to.
func CompareVersions(a, b string) int {
	whole := strings.Compare(a, b)
	for a != "" && b != "" {
		da, ra := digits(a)
		db, rb := digits(b)
		if da == "" || db == "" {
			switch {
			case a[0] == b[0]:
			case a[0] == '-':
				return -1
			case b[0] == '-':
				return 1
			default:
				return strings.Compare(a, b)
			}
			a, b = a[1:], b[1:]
			continue
		}
		da, db = strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
		if len(da) != len(db) {
			return len(da) - len(db)
		}
		if c := strings.Compare(da, db); c != 0 {
			return c
		}
		a, b = ra, rb
	}
	switch {
	case strings.HasPrefix(a, "-"):
		return -1
	case strings.HasPrefix(b, "-"):
		return 1
	case a != "":
		return 1
	case b != "":
		return -1
	}
	return whole
}

// digits is the run of digits s starts with, and what follows it.
func digits(s string) (run, rest string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}
