package stages

import "strings"

// WithoutFIPS is env without GOFIPS140 and without the fips140 setting of
// GODEBUG, its other settings kept. Terraform and the clouds' CLIs run
// outside FIPS 140-3 mode: fips140=only refuses the MD5 the S3 backend
// computes, and a cloud CLI's crypto is not what a --fips run proves.
func WithoutFIPS(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		switch key {
		case "GOFIPS140":
			continue
		case "GODEBUG":
			var kept []string
			for setting := range strings.SplitSeq(value, ",") {
				if name, _, _ := strings.Cut(setting, "="); strings.TrimSpace(name) != "fips140" && setting != "" {
					kept = append(kept, setting)
				}
			}
			if len(kept) == 0 {
				continue
			}
			kv = key + "=" + strings.Join(kept, ",")
		}
		out = append(out, kv)
	}
	return out
}
