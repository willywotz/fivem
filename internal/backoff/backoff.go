package backoff

import "time"

const minDelay = time.Second

// Next doubles cur for exponential backoff, starting at 1s and capping at max.
func Next(cur, max time.Duration) time.Duration {
	var next time.Duration
	switch {
	case cur <= 0:
		next = minDelay
	case max > 0 && cur >= max/2:
		next = max
	default:
		next = cur * 2
		if next < minDelay {
			next = minDelay
		}
	}
	if max > 0 && next > max {
		return max
	}
	return next
}
