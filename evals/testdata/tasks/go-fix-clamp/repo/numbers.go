// Package numbers has small numeric helpers.
package numbers

// Clamp limits n to the range [lo, hi].
func Clamp(n, lo, hi int) int {
	if n < lo {
		return n
	}
	if n > hi {
		return hi
	}
	return n
}
