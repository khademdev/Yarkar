package calc

import "testing"

func TestSum(t *testing.T) {
	cases := []struct {
		nums []int
		want int
	}{
		{nil, 0},
		{[]int{7}, 7},
		{[]int{1, 2, 3}, 6},
		{[]int{-1, 1, 5}, 5},
	}
	for _, c := range cases {
		if got := Sum(c.nums); got != c.want {
			t.Errorf("Sum(%v) = %d, want %d", c.nums, got, c.want)
		}
	}
}
