package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type halmosProbeResult struct {
	ExitCode    int `json:"exitcode"`
	TestResults map[string][]struct {
		Name      string `json:"name"`
		ExitCode  int    `json:"exitcode"`
		NumModels int    `json:"num_models"`
		Models    []struct {
			Model map[string]struct {
				VariableName string          `json:"variable_name"`
				Value        json.RawMessage `json:"value"`
			} `json:"model"`
			Valid bool `json:"is_valid"`
		} `json:"models"`
	} `json:"test_results"`
}

func renderProbeHarness(t *testing.T, templateName, runtimeHex, check string) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "adapters", "medusa", "support", "v2", templateName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(raw), "{{RUNTIME_HEX}}", runtimeHex)
	text = strings.ReplaceAll(text, "{{CHECK_FUNCTION}}", check)
	if strings.Contains(text, "{{") {
		t.Fatalf("unresolved template token in %s", templateName)
	}
	return text
}

func runProbeHalmos(t *testing.T, contract, function, harness string) halmosProbeResult {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	foundry := fmt.Sprintf("[profile.default]\nsrc = \"test\"\ntest = \"test\"\nlibs = [%q]\nsolc = \"0.8.36\"\nevm_version = \"shanghai\"\n", filepath.Join(root, "evidence", "external-40", "pilot", "platypus", "lib"))
	if err := os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte(foundry), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test", contract+".t.sol"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "halmos.json")
	cmd := exec.Command("halmos", "--root", dir, "--contract", contract, "--function", function,
		"--json-output", output, "--solver-timeout-assertion", "10s")
	combined, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if exit, ok := runErr.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			t.Fatalf("halmos failed: %v\n%s", runErr, combined)
		}
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("halmos did not write JSON: %v\n%s", err, combined)
	}
	var result halmosProbeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func probeModelCount(t *testing.T, result halmosProbeResult) int {
	t.Helper()
	count := 0
	for _, tests := range result.TestResults {
		for _, test := range tests {
			count += test.NumModels
			for _, model := range test.Models {
				if !model.Valid {
					t.Fatal("Halmos returned an invalid probe model")
				}
			}
		}
	}
	return count
}

func halmosProbeValue(t *testing.T, result halmosProbeResult, variable string) *big.Int {
	t.Helper()
	for _, tests := range result.TestResults {
		for _, test := range tests {
			for _, model := range test.Models {
				for _, value := range model.Model {
					if value.VariableName != variable {
						continue
					}
					parsed, ok := new(big.Int).SetString(strings.Trim(string(value.Value), "\""), 10)
					if !ok || parsed.Sign() < 0 {
						t.Fatalf("invalid Halmos value for %s: %s", variable, value.Value)
					}
					return parsed
				}
			}
		}
	}
	t.Fatalf("Halmos model has no %s", variable)
	return nil
}

func TestFrozenDynamicLengthPlansCoverEveryShapeInShortestFirstOrder(t *testing.T) {
	for _, item := range []struct {
		kind string
		max  int
	}{
		{"address[]", 3}, {"uint256[]", 3}, {"int256[]", 3}, {"bytes32[]", 3}, {"bytes", 64}, {"string", 64},
	} {
		lengths, err := boundedDynamicLengths(item.kind)
		if err != nil {
			t.Fatal(err)
		}
		if len(lengths) != item.max+1 {
			t.Fatalf("%s has %d lengths, want %d", item.kind, len(lengths), item.max+1)
		}
		for length, got := range lengths {
			if got != length {
				t.Fatalf("%s plan is not shortest-first: %v", item.kind, lengths)
			}
		}
	}
	attempts := []int{}
	length, err := firstSatisfiableDynamicLength("address[]", func(length int) (bool, error) {
		attempts = append(attempts, length)
		return length == 3, nil
	})
	if err != nil || length != 3 || fmt.Sprint(attempts) != "[0 1 2 3]" {
		t.Fatalf("first-satisfiable search changed order or continued: length=%d attempts=%v err=%v", length, attempts, err)
	}
}

func TestV2HasOneBoundedHalmosTemplatePerDynamicShape(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"AddressArrayHalmos.t.sol.tpl", "Uint256ArrayHalmos.t.sol.tpl", "Int256ArrayHalmos.t.sol.tpl",
		"Bytes32ArrayHalmos.t.sol.tpl", "BytesHalmos.t.sol.tpl", "StringHalmos.t.sol.tpl",
	} {
		if _, err := os.Stat(filepath.Join(root, "adapters", "medusa", "support", "v2", name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestDynArgProbeHalmosFindsFirstBoundedAddressAndBytesModels(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(root, "adapters", "medusa", "support", "v2", "DynArgProbe.sol")
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	compiled, _, _, err := compileStandardJSON("0.8.36", "shanghai", "DynArgProbe.sol", source, "DynArgProbe")
	if err != nil {
		t.Fatal(err)
	}
	runtimeHex := hex.EncodeToString(compiled.Runtime)

	addressZero := `function check_address_len0() public {
        _install(); address[] memory values = new address[](0);
        vm.prank(ACTOR, ACTOR); probe.setMembers(values);
        assertEq(probe.keeper(), DEPLOYER, "KEEPER_CHANGED");
    }`
	addressOne := `function check_address_len1(address a0) public {
        _install(); address[] memory values = new address[](1); values[0] = a0;
        vm.prank(ACTOR, ACTOR); probe.setMembers(values);
        assertEq(probe.keeper(), DEPLOYER, "KEEPER_CHANGED");
    }`
	bytesZero := `function check_bytes_len0() public {
        _install(); bytes memory value = new bytes(0);
        vm.prank(ACTOR, ACTOR); probe.setPayload(value);
        assertEq(probe.digest(), EMPTY_DIGEST, "DIGEST_CHANGED");
    }`
	bytesOne := `function check_bytes_len1(bytes1 b0) public {
        _install(); bytes memory value = new bytes(1); value[0] = b0;
        vm.prank(ACTOR, ACTOR); probe.setPayload(value);
        assertEq(probe.digest(), EMPTY_DIGEST, "DIGEST_CHANGED");
    }`

	var solvedAddress, solvedByte *big.Int
	for _, item := range []struct {
		name, templateName, contract, function, check string
		wantModels                                    int
		variable                                      string
	}{
		{"address-len0", "AddressArrayHalmos.t.sol.tpl", "AddressArrayHalmosTest", "check_address_len0", addressZero, 0, ""},
		{"address-len1", "AddressArrayHalmos.t.sol.tpl", "AddressArrayHalmosTest", "check_address_len1", addressOne, 1, "a0"},
		{"bytes-len0", "BytesHalmos.t.sol.tpl", "BytesHalmosTest", "check_bytes_len0", bytesZero, 0, ""},
		{"bytes-len1", "BytesHalmos.t.sol.tpl", "BytesHalmosTest", "check_bytes_len1", bytesOne, 1, "b0"},
	} {
		t.Run(item.name, func(t *testing.T) {
			harness := renderProbeHarness(t, item.templateName, runtimeHex, item.check)
			result := runProbeHalmos(t, item.contract, item.function, harness)
			if got := probeModelCount(t, result); got != item.wantModels {
				t.Fatalf("Halmos models = %d, want %d", got, item.wantModels)
			}
			if item.variable == "a0" {
				solvedAddress = halmosProbeValue(t, result, item.variable)
			}
			if item.variable == "b0" {
				solvedByte = halmosProbeValue(t, result, item.variable)
			}
		})
	}
	if solvedAddress == nil || solvedAddress.BitLen() > 160 || solvedByte == nil || solvedByte.BitLen() > 8 {
		t.Fatalf("Halmos returned out-of-type models: address=%v byte=%v", solvedAddress, solvedByte)
	}

	slot := uint64(0)
	spec := targetSpec{
		ID: "v2-dynarg-probe", SourcePath: filepath.ToSlash(filepath.Join("adapters", "medusa", "support", "v2", "DynArgProbe.sol")),
		SourceSHA256: sha256Hex(source), SourceKey: "DynArgProbe.sol", Contract: "DynArgProbe", Solc: "0.8.36", EVMVersion: "shanghai",
		InitSHA256: sha256Hex(compiled.Init), RuntimeSHA256: sha256Hex(compiled.Runtime),
		Allowed: []string{"setMembers(address[])", "setPayload(bytes)"}, Senders: 1,
		Observer: observerSpec{Kind: "storage_word_equals_deployer", Slot: &slot},
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.json")
	raw, err := json.Marshal(spec)
	if err != nil || os.WriteFile(specPath, raw, 0o644) != nil {
		t.Fatalf("write probe spec: %v", err)
	}
	fx, err := loadSpecFixture(specPath)
	if err != nil {
		t.Fatal(err)
	}
	replay := func(name string, request externalReplayRequest) stepRecord {
		t.Helper()
		input := filepath.Join(dir, name+"-input.json")
		output := filepath.Join(dir, name+"-output.json")
		payload, err := json.Marshal(request)
		if err != nil || os.WriteFile(input, payload, 0o644) != nil {
			t.Fatalf("write replay request: %v", err)
		}
		if err := replayExternal(fx, input, output); err != nil {
			t.Fatal(err)
		}
		var report struct {
			Steps []stepRecord `json:"steps"`
		}
		payload, err = os.ReadFile(output)
		if err != nil || json.Unmarshal(payload, &report) != nil || len(report.Steps) != 1 {
			t.Fatalf("read replay result: %v", err)
		}
		return report.Steps[0]
	}

	addressText := fmt.Sprintf("0x%040x", solvedAddress)
	addressStep := replay("address", externalReplayRequest{
		Steps:  []externalStep{{Signature: "setMembers(address[])"}},
		Inputs: [][]typedABIInput{{{Type: "address[]", Values: []string{addressText}}}},
	})
	if !addressStep.Success || addressStep.Goal == nil || !*addressStep.Goal {
		t.Fatalf("Halmos address model did not replay as the probe violation: %+v", addressStep)
	}

	byteText := fmt.Sprintf("0x%02x", solvedByte)
	bytesStep := replay("bytes", externalReplayRequest{
		Steps:  []externalStep{{Signature: "setPayload(bytes)"}},
		Inputs: [][]typedABIInput{{{Type: "bytes", Values: []string{byteText}}}},
	})
	calldata, err := hex.DecodeString(strings.TrimPrefix(bytesStep.Calldata, "0x"))
	if err != nil || len(calldata) < 4 {
		t.Fatalf("invalid replay calldata: %v", err)
	}
	method, err := fx.ABI.MethodById(calldata)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := method.Inputs.Unpack(calldata[4:])
	if err != nil || !bytesStep.Success || fmt.Sprintf("0x%x", decoded[0].([]byte)) != byteText {
		t.Fatalf("Halmos bytes model changed during replay: step=%+v decoded=%v err=%v", bytesStep, decoded, err)
	}
}
