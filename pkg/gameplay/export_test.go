package gameplay

// RefereeServed returns the moves and challenges xwordgame decided, by kind,
// since the process started.
func RefereeServed() map[string]int64 {
	out := map[string]int64{}
	refereeDecisions.Range(func(k, v any) bool {
		out[k.(string)] = v.(interface{ Load() int64 }).Load()
		return true
	})
	return out
}
