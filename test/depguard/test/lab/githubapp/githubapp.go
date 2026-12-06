// Package githubapp breaks lab-githubapp by importing an internal package
// other than internal/platform/private, which it passes with.
package githubapp

import (
	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/internal/platform/private"
)
