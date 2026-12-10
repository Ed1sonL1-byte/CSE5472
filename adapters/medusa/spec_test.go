package main

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var specCases = []string{"solidifi-01", "solidifi-02", "solidifi-03"}

// specPath returns the frozen target specification of one admitted SolidiFI
// case. The cases, their hashes and their observers were fixed before any
// search; these tests only check that the adapter reproduces them.
func specPath(t *testing.T, caseID string) string {
	t.Helper()
	return filepath.Join("..", "..", "evidence", "external-40", "solidifi_v1", "specs", caseID+".json")
}

func loadSpecJSON(t *testing.T, caseID string) targetSpec {
	t.Helper()
	raw, err := os.ReadFile(specPath(t, caseID))
	if err != nil {
		t.Fatal(err)
	}
	var spec targetSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

func decimal(text string) *big.Int {
	value, ok := new(big.Int).SetString(text, 10)
	if !ok {
		panic(text)
	}
	return value
}

func observeString(step stepRecord, index int) string {
	if index < len(step.Observe) {
		if text, ok := step.Observe[index].(string); ok {
			return text
		}
	}
	return ""
}

// A file-loaded target must reproduce the frozen source and bytecode hashes
// and expose exactly the declared call set and observer.
func TestSpecLoaderReproducesFrozenBytecode(t *testing.T) {
	for _, caseID := range specCases {
		t.Run(caseID, func(t *testing.T) {
			want := loadSpecJSON(t, caseID)
			fx, err := loadSpecFixture(specPath(t, caseID))
			if err != nil {
				t.Fatal(err)
			}
			if !fx.External || fx.Spec == nil || fx.Contract != want.Contract || fx.ID != caseID {
				t.Fatalf("loaded fixture is not the declared external target: %+v", fx)
			}
			if sha256Hex(fx.Init) != want.InitSHA256 || sha256Hex(fx.Runtime) != want.RuntimeSHA256 {
				t.Fatal("adapter compilation differs from the frozen bytecode")
			}
			if fx.Build.SourceKey != want.SourceKey || fx.Build.EVMVersion != want.EVMVersion {
				t.Fatalf("compile settings differ: %+v", fx.Build)
			}
			if len(fx.ForceSendInit) > 0 && fx.Build.ForceSendInitSHA256 != sha256Hex(fx.ForceSendInit) {
				t.Fatalf("forced-funding helper hash is missing from build metadata: %+v", fx.Build)
			}
			if len(fx.Allowed) != len(want.Allowed) {
				t.Fatalf("declared call set differs: %v", fx.Allowed)
			}
			for _, signature := range want.Allowed {
				if !fx.Allowed[signature] {
					t.Fatalf("declared call %s is missing", signature)
				}
			}
			if fx.PropertyID != want.Observer.Kind {
				t.Fatalf("observer kind %s differs from %s", fx.PropertyID, want.Observer.Kind)
			}
		})
	}
}

func TestSpecLoaderRejectsInvalidSpecifications(t *testing.T) {
	slot := uint64(4)
	cases := map[string]struct {
		base    string
		mutate  func(*targetSpec)
		message string
	}{
		"built-in id":      {"solidifi-01", func(s *targetSpec) { s.ID = "sb_auction_refund_dos" }, "built-in scenario"},
		"unknown observer": {"solidifi-01", func(s *targetSpec) { s.Observer.Kind = "payout_above_deposit" }, "unsupported observer"},
		"three senders":    {"solidifi-01", func(s *targetSpec) { s.Senders = 3 }, "one or two senders"},
		"bad source hash": {"solidifi-01", func(s *targetSpec) {
			s.SourceSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		}, "source hash"},
		"bad runtime hash": {"solidifi-01", func(s *targetSpec) {
			s.RuntimeSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		}, "bytecode hash"},
		"outside repository": {"solidifi-01", func(s *targetSpec) { s.SourcePath = "../elsewhere/buggy_1.sol"; s.SourceKey = "src/buggy_1.sol" }, "inside the repository"},
		"slot and getter": {"solidifi-02", func(s *targetSpec) {
			s.Observer = observerSpec{Kind: "mapping_sum_conservation", Slot: &slot, Getter: "balances(address)"}
		}, "either a getter or a slot"},
		"neither":          {"solidifi-02", func(s *targetSpec) { s.Observer = observerSpec{Kind: "mapping_sum_conservation"} }, "either a getter or a slot"},
		"missing argument": {"solidifi-02", func(s *targetSpec) { s.ConstructorArgs = nil }, "every constructor argument"},
	}
	for name, item := range cases {
		t.Run(name, func(t *testing.T) {
			spec := loadSpecJSON(t, item.base)
			item.mutate(&spec)
			path := filepath.Join(t.TempDir(), "spec.json")
			raw, _ := json.Marshal(spec)
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := loadSpecFixture(path)
			if err == nil {
				t.Fatal("loader accepted an invalid specification")
			}
			if !strings.Contains(err.Error(), item.message) {
				t.Fatalf("loader rejected for the wrong reason: %v", err)
			}
		})
	}
}

// Direct replay must reproduce the Foundry ground truth: the positive control
// violates the declared property on the original bytecode, the negative
// controls keep it, and the payout meter agrees with the target's own outflow.
func TestSpecReplayMatchesFoundryGroundTruth(t *testing.T) {
	two256 := new(big.Int).Lsh(big.NewInt(1), 256)
	cases := []struct {
		caseID  string
		request externalReplayRequest
		check   func(*testing.T, []stepRecord)
	}{
		{"solidifi-01", externalReplayRequest{Steps: []externalStep{{Signature: "callme_re_ent7()"}}},
			func(t *testing.T, steps []stepRecord) {
				step := steps[0]
				if !step.Success || step.Goal == nil || !*step.Goal || step.PropertyHolds == nil || *step.PropertyHolds {
					t.Fatalf("positive payout control was not a violation: %+v", step)
				}
				if step.SenderPayoutWei != decimal("10000000000000000000").String() {
					t.Fatalf("payout meter %s differs from 10 ether", step.SenderPayoutWei)
				}
				if observeString(step, 4) != decimal("90000000000000000000").String() || observeString(step, 1) != step.SenderPayoutWei {
					t.Fatalf("target balance or credited payout differs from 90 and 10 ether: %v", step.Observe)
				}
			}},
		{"solidifi-02", externalReplayRequest{Steps: []externalStep{
			{Signature: "transfer_intou26(address,uint256)", Argument: "1"},
			{Signature: "transfer_intou26(address,uint256)", Argument: "0"},
			{Signature: "transfer_intou26(address,uint256)", Argument: "5"},
			{Signature: "transfer_intou26(address,uint256)", Argument: "7"}},
			Addresses: [][]string{nil, nil, nil, {"0x0000000000000000000000000000000000010000"}}},
			func(t *testing.T, steps []stepRecord) {
				if !steps[0].Success || steps[0].Goal == nil || !*steps[0].Goal || observeString(steps[0], 1) != two256.String() {
					t.Fatalf("mint control was not a violation up to 2^256: %+v", steps[0])
				}
				for _, index := range []int{1, 2, 3} {
					if steps[index].Goal == nil || *steps[index].Goal {
						t.Fatalf("benign transfer %d was reported as a violation: %+v", index, steps[index])
					}
				}
			}},
		{"solidifi-03", externalReplayRequest{Steps: []externalStep{{Signature: "bug_tmstmp32()"}}},
			func(t *testing.T, steps []stepRecord) {
				if steps[0].Success || steps[0].Goal == nil || *steps[0].Goal || observeString(steps[0], 1) != "0" {
					t.Fatalf("zero-value bet must revert and keep the property: %+v", steps[0])
				}
			}},
	}
	for _, item := range cases {
		t.Run(item.caseID, func(t *testing.T) {
			fx, err := loadSpecFixture(specPath(t, item.caseID))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			input, output := filepath.Join(dir, "calls.json"), filepath.Join(dir, "replay.json")
			raw, _ := json.Marshal(item.request)
			if err := os.WriteFile(input, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := replayExternal(fx, input, output); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			var report struct{ Steps []stepRecord }
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			item.check(t, report.Steps)
		})
	}
}

// Real Medusa warmup through the file-loaded path. The same seed is run with
// the generic observer on and off: execution and the generated calls must be
// identical, only the property fields may differ. With the observer on, the
// one-call gadgets are reached by every warmup sequence (native saturation).
func TestSpecFuzzObserverOnOffAndNativeSaturation(t *testing.T) {
	if os.Getenv("SEEDBRIDGE_INTEGRATION") != "1" {
		t.Skip("set SEEDBRIDGE_INTEGRATION=1 to fuzz the file-loaded targets through Medusa")
	}
	for _, caseID := range []string{"solidifi-01", "solidifi-02"} {
		t.Run(caseID, func(t *testing.T) {
			var reports []runReport
			for _, enabled := range []bool{true, false} {
				fx, err := loadSpecFixture(specPath(t, caseID))
				if err != nil {
					t.Fatal(err)
				}
				name := "off"
				if enabled {
					name = "on"
				}
				root := filepath.Join(t.TempDir(), name)
				opts := runOptions{Output: filepath.Join(root, "warmup.json"), CorpusDir: filepath.Join(root, "corpus"),
					Seed: 7101, Tests: 8, MaxSteps: 1, Timeout: 30 * time.Second, Observe: enabled, External: true}
				if err := os.MkdirAll(opts.CorpusDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := runObserved(fx, opts); err != nil {
					t.Fatal(err)
				}
				reports = append(reports, readReport(t, opts.Output))
			}
			on, off := reports[0], reports[1]
			if on.Status != "complete" || off.Status != "complete" || on.CompletedSequences != 8 || off.CompletedSequences != 8 ||
				on.ObserverEnabled != true || off.ObserverEnabled != false || on.CoverageDigest != off.CoverageDigest {
				t.Fatalf("observer on/off changed run metadata: on=%+v off=%+v", on, off)
			}
			if on.Deployment["spec_observer"] != loadSpecJSON(t, caseID).Observer.Kind {
				t.Fatalf("deployment metadata names the wrong observer: %+v", on.Deployment)
			}
			hits := 0
			for index := range on.Sequences {
				left, right := on.Sequences[index], off.Sequences[index]
				if len(left.Steps) != 1 || len(right.Steps) != 1 {
					t.Fatalf("sequence %d is not one complete call", index)
				}
				a, b := left.Steps[0], right.Steps[0]
				if a.Calldata != b.Calldata || a.Status != b.Status || a.GasUsed != b.GasUsed || a.StateRootAfterObserver != b.StateRootAfterObserver {
					t.Fatalf("observer changed execution in sequence %d", index)
				}
				if !a.ObserverStateUnchanged || b.Goal != nil || b.PropertyHolds != nil || b.Ledger != nil || a.Goal == nil || a.PropertyHolds == nil || len(a.Ledger) == 0 {
					t.Fatalf("observer fields differ from the on/off contract in sequence %d", index)
				}
				if a.Success && *a.Goal {
					hits++
				}
			}
			if caseID == "solidifi-01" && (hits != 8 || on.Deployment["target_balance_wei"] != "100000000000000000000") {
				t.Fatalf("payout gadget was hit %d of 8 times or the target was not funded", hits)
			}
			if caseID == "solidifi-02" && hits < 6 {
				t.Fatalf("mint gadget was hit only %d of 8 times", hits)
			}
			t.Logf("%s: %d/8 native warmup sequences violate the property; observer on/off executions agree", caseID, hits)
		})
	}
}
