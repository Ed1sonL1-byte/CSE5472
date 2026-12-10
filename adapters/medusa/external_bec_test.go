package main

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"testing"
)

func TestBecBatchOverflowSpendNeedsCreatedBalance(t *testing.T) {
	fx, err := loadExternalFixture("bec_batchoverflow")
	if err != nil {
		t.Fatal(err)
	}
	if fx.Contract != "BecToken" || sha256Hex(fx.Runtime) != externalTargets[fx.ID].RuntimeSHA256 {
		t.Fatal("BEC source or runtime changed")
	}
	x := new(big.Int).Lsh(big.NewInt(1), 255).String()
	y := new(big.Int).Lsh(big.NewInt(1), 254).String()
	for _, item := range []struct {
		name      string
		calls     []externalStep
		success   []bool
		violation []bool
	}{
		{"full", []externalStep{{"batchTransfer(address[],uint256)", x}, {"transfer(address,uint256)", y}}, []bool{true, true}, []bool{false, true}},
		{"without_batch", []externalStep{{"transfer(address,uint256)", y}}, []bool{false}, []bool{false}},
	} {
		t.Run(item.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "calls.json")
			output := filepath.Join(t.TempDir(), "result.json")
			payload, err := json.Marshal(externalReplayRequest{Steps: item.calls})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, payload, 0644); err != nil {
				t.Fatal(err)
			}
			if err := replayExternal(fx, path, output); err != nil {
				t.Fatal(err)
			}
			var report struct {
				Steps []stepRecord `json:"steps"`
			}
			payload, err = os.ReadFile(output)
			if err != nil || json.Unmarshal(payload, &report) != nil {
				t.Fatalf("cannot read BEC replay: %v", err)
			}
			if len(report.Steps) != len(item.calls) {
				t.Fatal("wrong number of BEC calls")
			}
			for i, step := range report.Steps {
				if step.Success != item.success[i] || step.PropertyHolds == nil || *step.PropertyHolds == item.violation[i] ||
					step.Goal == nil || *step.Goal != item.violation[i] ||
					!step.ObserverStateUnchanged || step.StateRootBeforeObserver != step.StateRootAfterObserver {
					t.Fatalf("BEC step %d: %+v", i, step)
				}
			}
		})
	}
}
