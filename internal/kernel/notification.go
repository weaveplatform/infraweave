package kernel

import "context"

// NotificationCounts answers how many open notifications concern each of
// ids, leaving out those with none and, for a principal that may not read
// the notification inbox, all of them. The domains whose entities show the
// count are constructed before the inbox and are bound to it afterwards.
type NotificationCounts func(ctx context.Context, p Principal, ids []ULID) (map[ULID]int32, error)

// Of is n's answer, or none while n is not bound.
func (n NotificationCounts) Of(ctx context.Context, p Principal, ids []ULID) (map[ULID]int32, error) {
	if n == nil {
		return map[ULID]int32{}, nil
	}
	return n(ctx, p, ids)
}
