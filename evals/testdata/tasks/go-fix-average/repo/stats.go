// Package stats has small numeric helpers.
package stats

// Average returns the arithmetic mean of nums, or 0 for empty input.
func Average(nums []int) float64 {
	if len(nums) == 0 {
		return 0
	}
	total := 0
	for _, n := range nums {
		total += n
	}
	return float64(total)
}
