package mid

import "example.com/fixture/internal/leaf"

// Mid calls leaf.
func Mid() int { return leaf.Leaf() }
