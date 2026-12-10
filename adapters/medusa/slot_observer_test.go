package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The slot observer is checked on a toy contract whose only behavior is
// "slot 0 starts as the deployer and overwrite can replace it". The scored
// array-alias case is not an input of this test.
func TestStorageWordObserverOnToyContract(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join("adapters", "medusa", "support", "SlotKeeperProbe.sol")
	source, err := os.ReadFile(filepath.Join(root, sourcePath))
	if err != nil {
		t.Fatal(err)
	}
	compiled, _, _, err := compileStandardJSON("0.8.36", "shanghai", "SlotKeeperProbe.sol", source, "SlotKeeperProbe")
	if err != nil {
		t.Fatal(err)
	}
	slot := uint64(0)
	spec := targetSpec{
		ID: "slot-keeper-probe", SourcePath: sourcePath, SourceSHA256: sha256Hex(source),
		SourceKey: "SlotKeeperProbe.sol", Contract: "SlotKeeperProbe", Solc: "0.8.36", EVMVersion: "shanghai",
		InitSHA256: sha256Hex(compiled.Init), RuntimeSHA256: sha256Hex(compiled.Runtime),
		Allowed: []string{"overwrite(address)"}, Senders: 1,
		ConstructorArgs: map[string]any{},
		Observer:        observerSpec{Kind: "storage_word_equals_deployer", Slot: &slot},
	}
	specPath := filepath.Join(t.TempDir(), "spec.json")
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	fx, err := loadSpecFixture(specPath)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keep := externalReplayRequest{Steps: []externalStep{{Signature: "overwrite(address)"}},
		Addresses: [][]string{{deployer.Hex()}}}
	change := externalReplayRequest{Steps: []externalStep{{Signature: "overwrite(address)"}},
		Addresses: [][]string{{actor.Hex()}}}
	for _, item := range []struct {
		name    string
		request externalReplayRequest
		goal    bool
	}{{"same-deployer", keep, false}, {"other-address", change, true}} {
		t.Run(item.name, func(t *testing.T) {
			input, output := filepath.Join(dir, item.name+"-in.json"), filepath.Join(dir, item.name+"-out.json")
			encoded, err := json.Marshal(item.request)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(input, encoded, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := replayExternal(fx, input, output); err != nil {
				t.Fatal(err)
			}
			reportRaw, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			var report struct{ Steps []stepRecord }
			if err := json.Unmarshal(reportRaw, &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Steps) != 1 || report.Steps[0].Goal == nil || *report.Steps[0].Goal != item.goal {
				t.Fatalf("slot observer goal = %v, want %v", report.Steps[0].Goal, item.goal)
			}
		})
	}
}
