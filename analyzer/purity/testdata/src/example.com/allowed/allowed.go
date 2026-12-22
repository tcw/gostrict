// want package:"pure"

// Package allowed imports only packages that are allowed without a marker.
//
//strict:pure
package allowed

import (
	_ "example.com/trusted"

	"github.com/tcw/gostrict/contract"
)

func F(x int) { contract.Require(x > 0, "x is positive") }
