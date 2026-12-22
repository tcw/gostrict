package purity_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/tcw/gostrict/analyzer/purity"
)

func TestPurity(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), purity.Analyzer, "example.com/core", "example.com/shell", "example.com/mathx", "example.com/files")
}

// Listing a package in -allow must not drop the contract package.
func TestAllowKeepsContract(t *testing.T) {
	if err := purity.Analyzer.Flags.Set("allow", "example.com/trusted"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := purity.Analyzer.Flags.Set("allow", ""); err != nil {
			t.Error(err)
		}
	})
	analysistest.Run(t, analysistest.TestData(), purity.Analyzer, "example.com/allowed")
}
