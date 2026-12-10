package main

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestExternalReplayReadsPublicCountWithoutChangingBytecode(t *testing.T) {
	cases := []struct {
		id       string
		steps    []externalStep
		expected []*big.Int
		holds    []bool
	}{
		{"sb_multitx_onefunc", []externalStep{{"run(uint256)", "2"}, {"run(uint256)", "2"}},
			[]*big.Int{big.NewInt(1), maxUint256()}, []bool{true, false}},
		{"sb_multitx_onefunc", []externalStep{{"run(uint256)", "1"}, {"run(uint256)", "1"}},
			[]*big.Int{big.NewInt(1), big.NewInt(0)}, []bool{true, true}},
		{"sb_multitx_multifunc", []externalStep{{"init()", ""}, {"run(uint256)", "2"}},
			[]*big.Int{big.NewInt(1), maxUint256()}, []bool{true, false}},
		{"sb_multitx_multifunc", []externalStep{{"run(uint256)", "2"}},
			[]*big.Int{big.NewInt(1)}, []bool{true}},
		{"sb_overflow_benign", []externalStep{{"run(uint256)", "2"}},
			[]*big.Int{big.NewInt(1)}, []bool{true}},
		{"sb_single_tx_monotonic", []externalStep{{"overflowaddtostate(uint256)", "2"}, {"underflowtostate(uint256)", "1"}, {"underflowtostate(uint256)", "3"}},
			[]*big.Int{big.NewInt(3), big.NewInt(2), maxUint256()}, []bool{true, true, false}},
	}
	for _, item := range cases {
		name := item.id
		for _, step := range item.steps {
			name += "/" + step.Signature + ":" + step.Argument
		}
		t.Run(name, func(t *testing.T) {
			fx, err := loadExternalFixture(item.id)
			if err != nil {
				t.Fatal(err)
			}
			if fx.RevertedExpected != "none" || !fx.External || fx.Getter != "count" {
				t.Fatalf("external metadata = %+v", fx)
			}
			spec := externalTargets[item.id]
			if sha256Hex(fx.Init) != spec.InitSHA256 || sha256Hex(fx.Runtime) != spec.RuntimeSHA256 {
				t.Fatal("compiled bytecode differs from the pinned hash")
			}
			dir := t.TempDir()
			input := filepath.Join(dir, "calls.json")
			output := filepath.Join(dir, "replay.json")
			encoded, err := json.Marshal(externalReplayRequest{Steps: item.steps})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(input, encoded, 0644); err != nil {
				t.Fatal(err)
			}
			if err := replayExternal(fx, input, output); err != nil {
				t.Fatal(err)
			}
			var report struct {
				Mode                string `json:"mode"`
				RepairedCounterpart string `json:"repaired_counterpart"`
				FuzzerPrefix        bool   `json:"fuzzer_prefix"`
				Steps               []stepRecord
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			if report.Mode != "external_direct_replay" || report.RepairedCounterpart != "none" || report.FuzzerPrefix {
				t.Fatalf("unexpected report metadata: %+v", report)
			}
			if len(report.Steps) != len(item.expected) {
				t.Fatalf("step count %d", len(report.Steps))
			}
			for index, step := range report.Steps {
				if !step.Success || !step.ObserverStateUnchanged || step.StateRootBeforeObserver != step.StateRootAfterObserver {
					t.Fatalf("step %d changed state or reverted: %+v", index, step)
				}
				if step.Observe[0] != item.expected[index].String() || step.PropertyHolds == nil || *step.PropertyHolds != item.holds[index] {
					t.Fatalf("step %d count/property = %v / %v", index, step.Observe, step.PropertyHolds)
				}
				if step.From != actor.Hex() || step.To != targetAddress.Hex() || step.Value != "0" {
					t.Fatalf("step %d actor/value changed", index)
				}
			}
		})
	}
}

func TestExternalMonotonicPropertyChecksStateTransition(t *testing.T) {
	step := stepRecord{Signature: "underflowtostate(uint256)", Arguments: []string{"2"}, Success: true}
	holds, err := externalMonotonicProperty("3", "1", &step)
	if err != nil || !holds {
		t.Fatalf("normal subtraction rejected: holds=%v err=%v", holds, err)
	}
	holds, err = externalMonotonicProperty("1", maxUint256().String(), &step)
	if err != nil || holds {
		t.Fatalf("underflow not classified: holds=%v err=%v", holds, err)
	}
	if _, err = externalMonotonicProperty("3", "0", &step); err == nil {
		t.Fatal("wrong post-count accepted")
	}
	step.Success = false
	if _, err = externalMonotonicProperty("3", "1", &step); err == nil {
		t.Fatal("reverted call changed state")
	}
}

func TestExternalFibonacciGroundTruthAndObserver(t *testing.T) {
	fx, err := loadExternalFixture("sb_fibonacci_postcondition")
	if err != nil {
		t.Fatal(err)
	}
	if fx.Contract != "FibonacciLib" || !fx.Allowed["setStart(uint256)"] ||
		sha256Hex(fx.Runtime) != externalTargets[fx.ID].RuntimeSHA256 {
		t.Fatal("selected Fibonacci contract or pinned runtime changed")
	}
	maximum := maxUint256().String()
	for _, item := range []struct {
		name  string
		calls []externalStep
		state [][2]string
		holds []bool
	}{
		{"normal", []externalStep{{"setStart(uint256)", "3"}, {"setFibonacci(uint256)", "1"}},
			[][2]string{{"3", "0"}, {"3", "4"}}, []bool{true, true}},
		{"overflow", []externalStep{{"setStart(uint256)", maximum}, {"setFibonacci(uint256)", "1"}},
			[][2]string{{maximum, "0"}, {maximum, "0"}}, []bool{true, false}},
		{"omitted", []externalStep{{"setFibonacci(uint256)", "1"}},
			[][2]string{{"0", "1"}}, []bool{true}},
	} {
		t.Run(item.name, func(t *testing.T) {
			input := filepath.Join(t.TempDir(), "calls.json")
			output := filepath.Join(t.TempDir(), "replay.json")
			data, _ := json.Marshal(externalReplayRequest{Steps: item.calls})
			if err := os.WriteFile(input, data, 0644); err != nil {
				t.Fatal(err)
			}
			if err := replayExternal(fx, input, output); err != nil {
				t.Fatal(err)
			}
			var report struct {
				Steps []stepRecord `json:"steps"`
			}
			data, err := os.ReadFile(output)
			if err != nil || json.Unmarshal(data, &report) != nil {
				t.Fatalf("cannot read concrete ground truth: %v", err)
			}
			if len(report.Steps) != len(item.calls) {
				t.Fatal("wrong number of concrete calls")
			}
			for i, step := range report.Steps {
				if !step.Success || !step.ObserverStateUnchanged || step.StateRootBeforeObserver != step.StateRootAfterObserver ||
					step.Observe[0] != item.state[i][0] || step.Observe[1] != item.state[i][1] ||
					step.PropertyHolds == nil || *step.PropertyHolds != item.holds[i] {
					t.Fatalf("unexpected step %d: %+v", i, step)
				}
			}
		})
	}
}

func TestExternalScenarioRejectsOwnedFixtureAndUnknownCall(t *testing.T) {
	if _, err := loadExternalFixture("phase_counter"); err == nil {
		t.Fatal("owned fixture accepted as an external scenario")
	}
	fx, err := loadExternalFixture("sb_overflow_benign")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := externalCalldata(fx, "init()", nil); err == nil {
		t.Fatal("benign target accepted init()")
	}
}

func TestExternalArrayAppendThenRemoveDependsOnIntermediateState(t *testing.T) {
	fx, err := loadExternalFixture("sbe_array")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name     string
		steps    []externalStep
		expected [][]string
		lastOK   bool
	}{
		{"full", []externalStep{{"push(uint256)", "7"}, {"push(uint256)", "1"}, {"remove(uint256)", "1"}},
			[][]string{{"7"}, {"7", "1"}, {"7", "0"}}, true},
		{"without_append", []externalStep{{"push(uint256)", "7"}, {"remove(uint256)", "1"}},
			[][]string{{"7"}, {"7"}}, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sequence.json")
			data, _ := json.Marshal(externalReplayRequest{Steps: item.steps})
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(t.TempDir(), "result.json")
			if err := replayExternal(fx, path, output); err != nil {
				t.Fatal(err)
			}
			var report struct {
				Steps []stepRecord `json:"steps"`
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Steps) != len(item.expected) {
				t.Fatal("unexpected executed call count")
			}
			for index, step := range report.Steps {
				if step.ExternalArray == nil || !reflect.DeepEqual(*step.ExternalArray, item.expected[index]) ||
					!step.ObserverStateUnchanged || step.StateRootBeforeObserver != step.StateRootAfterObserver ||
					step.Success != (index < len(item.expected)-1 || item.lastOK) {
					t.Fatalf("step %d: %+v", index, step)
				}
			}
		})
	}
}

func TestExternalFuzzerObserverDoesNotChangeReplayFeedback(t *testing.T) {
	if os.Getenv("SEEDBRIDGE_INTEGRATION") != "1" {
		t.Skip("set SEEDBRIDGE_INTEGRATION=1 to replay pinned external corpus through Medusa")
	}
	cases := []struct{ fixture, source string }{
		{"sb_multitx_onefunc", "evidence/stage6/p3/onefunc/native-sequence.json"},
		{"sb_overflow_benign", "evidence/stage6/p3/benign/native-prefix.json"},
		{"sb_single_tx_monotonic", "evidence/external-two-input-safety/raw/full.native.json"},
		{"sb_fibonacci_postcondition", "evidence/external-controlled-study/raw/full.native.json"},
		{"bec_batchoverflow", "evidence/external-bec/raw/full.native.json"},
	}
	for _, item := range cases {
		t.Run(item.fixture, func(t *testing.T) {
			fx, err := loadExternalFixture(item.fixture)
			if err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(fx.Root, item.source)
			sequence, err := readSequence(original, fx)
			if err != nil {
				t.Fatal(err)
			}
			var reports []runReport
			for _, enabled := range []bool{true, false} {
				name := "off"
				if enabled {
					name = "on"
				}
				root := filepath.Join(t.TempDir(), name)
				corpus := filepath.Join(root, "corpus")
				if _, err := writeSequence(filepath.Join(corpus, "call_sequences", "input.json"), sequence); err != nil {
					t.Fatal(err)
				}
				opts := runOptions{Output: filepath.Join(root, "observed.json"), CorpusDir: corpus,
					Seed: 1, Tests: 1, MaxSteps: len(sequence), Timeout: 30 * time.Second,
					Observe: enabled, External: true}
				if err := runObserved(fx, opts); err != nil {
					t.Fatal(err)
				}
				report := readReport(t, opts.Output)
				if report.Mode != "external_native_replay" || report.Status != "complete" ||
					report.ObserverEnabled != enabled || report.CompletedSequences != 1 {
					t.Fatalf("unexpected external replay metadata: %+v", report)
				}
				reports = append(reports, report)
			}
			on, off := reports[0], reports[1]
			if on.CoverageBranches == 0 || on.CoverageBranches != off.CoverageBranches ||
				on.CoverageDigest != off.CoverageDigest ||
				!reflect.DeepEqual(on.CoverageMarkers, off.CoverageMarkers) ||
				!reflect.DeepEqual(on.CoverageMarkerHits, off.CoverageMarkerHits) {
				t.Fatal("external observer changed aggregate Medusa coverage feedback")
			}
			left, right := on.Sequences[len(on.Sequences)-1], off.Sequences[len(off.Sequences)-1]
			if !left.Replayed || !right.Replayed || !left.Complete || !right.Complete ||
				left.Admitted != right.Admitted || left.AdmissionStatus != right.AdmissionStatus ||
				left.MedusaHash != right.MedusaHash || len(left.Steps) != len(right.Steps) {
				t.Fatal("external observer changed replay or admission")
			}
			for index, a := range left.Steps {
				b := right.Steps[index]
				if a.Calldata != b.Calldata || a.Status != b.Status || a.GasUsed != b.GasUsed ||
					a.BlockNumber != b.BlockNumber || a.BlockTimestamp != b.BlockTimestamp ||
					a.StateRootAfterObserver != b.StateRootAfterObserver ||
					a.CoverageBranches != b.CoverageBranches || a.CoverageDigest != b.CoverageDigest ||
					a.CumulativeCoverageDigest != b.CumulativeCoverageDigest ||
					!a.ObserverStateUnchanged || !b.ObserverStateUnchanged {
					t.Fatalf("external observer changed execution or coverage at step %d", index)
				}
			}
			t.Logf("%s: %d replayed calls, coverage %s, admission %s agree with observer on/off",
				item.fixture, len(left.Steps), on.CoverageDigest, left.AdmissionStatus)
		})
	}
}

func maxUint256() *big.Int {
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
}
