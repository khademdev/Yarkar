package stats

import "testing"

func TestAverage(t *testing.T) {
	cases := []struct {
		nums []int
		want float64
	}{
		{nil, 0},
		{[]int{5}, 5},
		{[]int{2, 4, 6}, 4},
		{[]int{-2, 2}, 0},
	}
	for _, c := range cases {
		if got := Average(c.nums); got != c.want {
			t.Errorf("Average(%v) = %v, want %v", c.nums, got, c.want)
		}
	}
}
