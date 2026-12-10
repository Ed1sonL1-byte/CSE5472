package main

import (
	"testing"

	"github.com/crytic/medusa-geth/common"
	"github.com/crytic/medusa-geth/crypto"
	"github.com/crytic/medusa/fuzzing/coverage"
)

func TestCoverageSnapshotMultiAccountsForCallbackBytecode(t *testing.T) {
	maps := coverage.NewCoverageMaps()
	codes := [][]byte{{0x00}, {0x5b, 0x00}}
	for index, code := range codes {
		address := common.HexToAddress("0x1")
		address[19] = byte(index + 1)
		hash := crypto.Keccak256Hash(code)
		marker := uint64(coverage.ENTER_MARKER_XOR) << 32
		if _, err := maps.UpdateAt(address, hash, marker); err != nil {
			t.Fatal(err)
		}
	}
	identities, hits, digest, err := coverageSnapshotMulti(maps, codes)
	if err != nil {
		t.Fatal(err)
	}
	if len(identities) != 2 || len(hits) != 2 || digest == "" {
		t.Fatalf("callback coverage was omitted: %v %v %q", identities, hits, digest)
	}
	if _, _, _, err := coverageSnapshotMulti(maps, codes[:1]); err == nil {
		t.Fatal("omitting the callback runtime must fail closed")
	}
}

func TestReentryConservationKeepsLargeValidLedgerState(t *testing.T) {
	holds, err := independentSafetyProperty("reentry_conservation", []any{"100", "200", "0", true})
	if err != nil || holds {
		t.Fatalf("a concrete overpayment must be a property violation, not an observer error: %v %v", holds, err)
	}
	if _, err := independentSafetyProperty("allocation_conservation", []any{"100", "200", "0", true}); err == nil {
		t.Fatal("the existing accounting case must retain its original finite bounds")
	}
}
