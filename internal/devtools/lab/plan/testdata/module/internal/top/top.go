package top

import "example.com/fixture/internal/mid"

// Top calls mid.
func Top() int { return mid.Mid() }
