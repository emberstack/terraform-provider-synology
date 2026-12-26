package storage_test

import (
	"strings"
)

// plan builds a 168-hour plan with the given hours of the given days on.
func plan(days map[int][]int) string {
	b := []byte(strings.Repeat("0", 168))
	for d, hours := range days {
		for _, h := range hours {
			b[24*d+h] = '1'
		}
	}

	return string(b)
}
