package evidence

import (
	"regexp"
	"slices"
	"strings"
)

// Identifier is a value that names a cloud account, under the key that
// replaces it.
type Identifier struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// shape is a place an identifier stands in text, its value the expression's
// one group.
type shape struct {
	key string
	re  *regexp.Regexp
}

const (
	guid      = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`
	projectID = `[a-z][a-z0-9-]{4,28}[a-z0-9]`
)

// shapes are where a role, a key, a service account, a resource path and an
// inputs file name an account. A GUID alone on a line is a tenant or a
// subscription given as its own value.
var shapes = func() []shape {
	all := make([]shape, 0, len(Redacted)+8)
	for _, key := range Redacted {
		all = append(all, shape{key, regexp.MustCompile(`"(?:[a-z0-9_]+_)?` + key + `"\s*:\s*"?([^"\s,}]+)`)})
	}
	return append(all,
		shape{"account_id", regexp.MustCompile(`arn:aws[a-z-]*:[^:\s"]*:[^:\s"]*:([0-9]{12})\b`)},
		shape{"subscription_id", regexp.MustCompile(`(?i)/subscriptions/(` + guid + `)`)},
		shape{"tenant_id", regexp.MustCompile(`(?i)/tenants/(` + guid + `)`)},
		shape{"tenant_or_subscription_id", regexp.MustCompile(`(?m)^\s*(` + guid + `)\s*$`)},
		shape{"account_id", regexp.MustCompile(`(?m)^\s*([0-9]{12})\s*$`)},
		shape{"project_number", regexp.MustCompile(`projects/([0-9]{6,})\b`)},
		shape{"project_id", regexp.MustCompile(`projects/(` + projectID + `)\b`)},
		shape{"project_id", regexp.MustCompile(`@(` + projectID + `)\.iam\.gserviceaccount\.com`)},
	)
}()

// IdentifiersIn returns the account identifiers text names, each value once.
func IdentifiersIn(text string) []Identifier {
	var found []Identifier
	for _, s := range shapes {
		for _, m := range s.re.FindAllStringSubmatch(text, -1) {
			if !slices.ContainsFunc(found, func(i Identifier) bool { return i.Value == m[1] }) {
				found = append(found, Identifier{s.key, m[1]})
			}
		}
	}
	return found
}

var (
	wholeGUID = regexp.MustCompile(`^` + guid + `$`)
	number    = regexp.MustCompile(`^[0-9]+$`)
)

// The shortest beginnings of a value that name it: a GUID's first group and
// ten digits of a number are too long to appear by chance, and a shorter
// one is a truncated value only before an ellipsis.
const (
	guidBeginning     = 8
	numberBeginning   = 10
	ellipsisBeginning = 4
)

// Truncated matches value whole or cut short, as Terraform prints a long
// resource ID: a beginning before "..." or "…", which stays out of the
// first group, and a beginning of a GUID or a number that names it alone.
func Truncated(value string) *regexp.Regexp {
	alone := len(value)
	switch {
	case wholeGUID.MatchString(value):
		alone = guidBeginning
	case number.MatchString(value):
		alone = numberBeginning
	}
	// The longest beginning first: an alternation takes the first that
	// matches, and a shorter one would leave the rest in the text.
	var long, short []string
	for n := len(value); n >= min(ellipsisBeginning, len(value)); n-- {
		beginning := regexp.QuoteMeta(value[:n])
		if n >= alone || n == len(value) {
			long = append(long, beginning)
		} else {
			short = append(short, beginning)
		}
	}
	re := `(?i)(` + strings.Join(long, "|") + `)`
	if len(short) > 0 {
		re += `|(` + strings.Join(short, "|") + `)(\.\.\.|…)`
	}
	return regexp.MustCompile(re)
}
