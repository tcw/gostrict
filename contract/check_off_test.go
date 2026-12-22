//go:build nocontracts

package contract_test

import (
	"testing"

	"github.com/tcw/gostrict/contract"
)

func TestDisabled(t *testing.T) {
	if contract.Enabled {
		t.Error("Enabled is true in a nocontracts build")
	}
	// None of these may panic.
	contract.Require(false, "pre")
	contract.Ensure(false, "post")
	contract.Invariant(false, "inv")
}
