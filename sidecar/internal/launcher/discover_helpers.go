package launcher

import "sort"

// keysOfInt 返回 map 的 key 切片（排序，便于日志可读）。
func keysOfInt(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
