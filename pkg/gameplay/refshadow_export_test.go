package gameplay

import "sync/atomic"

// For the external test package's TestMain, which runs every test with the
// referee shadow on.

// WaitRefereeShadow waits for every referee comparison still running.
func WaitRefereeShadow() { refShadowInFlight.Wait() }

// RefereeShadowCounts returns ok, mismatch, skipped and errored counts by
// move kind and challenge rule, and starts them again.
func RefereeShadowCounts() map[string][4]int64 {
	out := map[string][4]int64{}
	for k, n := range refCounts.take() {
		out[k] = [4]int64{n[outcomeOK], n[outcomeMismatch], n[outcomeSkipped], n[outcomeErrored]}
	}
	return out
}

// RefereeShadowPeek sums the counts of every key starting with prefix,
// without starting them again.
func RefereeShadowPeek(prefix string) [4]int64 {
	refCounts.mu.Lock()
	defer refCounts.mu.Unlock()
	var out [4]int64
	for k, n := range refCounts.m {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			for o := range out {
				out[o] += n[o].Load()
			}
		}
	}
	return out
}

// RefereeServed returns the moves and challenges xwordgame decided and
// served, by kind, and after how many macondo's rebuilt copy disagreed.
func RefereeServed() (map[string]int64, int64) {
	out := map[string]int64{}
	refereeDecisions.Range(func(k, v any) bool {
		out[k.(string)] = v.(*atomic.Int64).Load()
		return true
	})
	return out, refereeDivergences.Load()
}
