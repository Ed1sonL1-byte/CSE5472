package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crytic/medusa-geth/crypto"
)

const v2ERC20Supply = "1000000000000000000000000"

func TestERC20ProbeUsesGenericSpecHarnessSemantics(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(root, "adapters", "medusa", "support", "v2", "ERC20Probe.sol")
	tokenPath := filepath.Join(root, "adapters", "medusa", "support", "v2", "SeedBridgeERC20.sol")
	targetSource, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	tokenSource, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	targetBuild, _, _, err := compileStandardJSON("0.8.36", "shanghai", "ERC20Probe.sol", targetSource, "ERC20Probe")
	if err != nil {
		t.Fatal(err)
	}
	tokenBuild, _, _, err := compileStandardJSON("0.8.36", "shanghai", "SeedBridgeERC20.sol", tokenSource, "SeedBridgeERC20")
	if err != nil {
		t.Fatal(err)
	}
	tokenAddress := crypto.CreateAddress(deployer, 1)
	spec := targetSpec{
		ID: "v2-erc20-probe", SourcePath: filepath.ToSlash(filepath.Join("adapters", "medusa", "support", "v2", "ERC20Probe.sol")),
		SourceSHA256: sha256Hex(targetSource), SourceKey: "ERC20Probe.sol", Contract: "ERC20Probe", Solc: "0.8.36", EVMVersion: "shanghai",
		InitSHA256: sha256Hex(targetBuild.Init), RuntimeSHA256: sha256Hex(targetBuild.Runtime),
		Allowed: []string{"distributeFrom(address,address,uint256)"}, Senders: 1,
		ConstructorArgs: map[string]any{"token_": tokenAddress.Hex()},
		Observer:        observerSpec{Kind: "erc20_supply_conservation"},
		ERC20: &erc20Spec{
			Contract: "SeedBridgeERC20", SourcePath: filepath.ToSlash(filepath.Join("adapters", "medusa", "support", "v2", "SeedBridgeERC20.sol")),
			SourceKey: "SeedBridgeERC20.sol", SourceSHA256: sha256Hex(tokenSource), Solc: "0.8.36", EVMVersion: "shanghai",
			InitSHA256: sha256Hex(tokenBuild.Init), RuntimeSHA256: sha256Hex(tokenBuild.Runtime), Address: tokenAddress.Hex(),
			TotalSupply: v2ERC20Supply, ApproveTarget: true,
		},
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.json")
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

	replay := func(name, amount string) stepRecord {
		t.Helper()
		request := externalReplayRequest{
			Steps: []externalStep{{Signature: "distributeFrom(address,address,uint256)"}},
			Inputs: [][]typedABIInput{{
				{Type: "address", Values: []string{deployer.Hex()}},
				{Type: "address", Values: []string{other.Hex()}},
				{Type: "uint256", Values: []string{amount}},
			}},
		}
		input := filepath.Join(dir, name+"-input.json")
		output := filepath.Join(dir, name+"-output.json")
		payload, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(input, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := replayExternal(fx, input, output); err != nil {
			t.Fatal(err)
		}
		var report struct {
			Steps []stepRecord   `json:"steps"`
			ERC20 map[string]any `json:"erc20"`
		}
		payload, err = os.ReadFile(output)
		if err != nil || json.Unmarshal(payload, &report) != nil || len(report.Steps) != 1 {
			t.Fatalf("read replay output: %v", err)
		}
		if report.ERC20["address"] != fx.ERC20Address.Hex() || report.ERC20["total_supply"] != v2ERC20Supply ||
			report.ERC20["runtime_sha256"] != sha256Hex(fx.ERC20Runtime) {
			t.Fatalf("direct replay omits the frozen ERC20 metadata: %+v", report.ERC20)
		}
		return report.Steps[0]
	}

	positive := replay("positive", "7")
	if !positive.Success || positive.Goal == nil || *positive.Goal || positive.PropertyHolds == nil || !*positive.PropertyHolds {
		t.Fatalf("standard transferFrom semantics failed: %+v", positive)
	}
	if len(positive.Observe) < 5 || positive.Observe[0] != v2ERC20Supply || positive.Observe[1] != new(big.Int).Sub(decimal(v2ERC20Supply), big.NewInt(7)).String() || positive.Observe[2] != "7" {
		t.Fatalf("unexpected ERC20 balances: %v", positive.Observe)
	}

	over := new(big.Int).Add(decimal(v2ERC20Supply), big.NewInt(1)).String()
	negative := replay("insufficient", over)
	if negative.Success || negative.Goal == nil || *negative.Goal || negative.PropertyHolds == nil || !*negative.PropertyHolds {
		t.Fatalf("insufficient transferFrom control failed: %+v", negative)
	}
	if len(negative.Observe) < 5 || negative.Observe[0] != v2ERC20Supply || negative.Observe[1] != v2ERC20Supply || negative.Observe[2] != "0" {
		t.Fatalf("reverted ERC20 call changed balances: %v", negative.Observe)
	}
}

func loadERC20ProbeFixtureForTest(t *testing.T) *fixture {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	targetRel := filepath.ToSlash(filepath.Join("adapters", "medusa", "support", "v2", "ERC20Probe.sol"))
	tokenRel := filepath.ToSlash(filepath.Join("adapters", "medusa", "support", "v2", "SeedBridgeERC20.sol"))
	targetSource, err := os.ReadFile(filepath.Join(root, targetRel))
	if err != nil {
		t.Fatal(err)
	}
	tokenSource, err := os.ReadFile(filepath.Join(root, tokenRel))
	if err != nil {
		t.Fatal(err)
	}
	targetBuild, _, _, err := compileStandardJSON("0.8.36", "shanghai", "ERC20Probe.sol", targetSource, "ERC20Probe")
	if err != nil {
		t.Fatal(err)
	}
	tokenBuild, _, _, err := compileStandardJSON("0.8.36", "shanghai", "SeedBridgeERC20.sol", tokenSource, "SeedBridgeERC20")
	if err != nil {
		t.Fatal(err)
	}
	tokenAddress := crypto.CreateAddress(deployer, 1)
	spec := targetSpec{
		ID: "v2-erc20-probe", SourcePath: targetRel, SourceSHA256: sha256Hex(targetSource), SourceKey: "ERC20Probe.sol",
		Contract: "ERC20Probe", Solc: "0.8.36", EVMVersion: "shanghai", InitSHA256: sha256Hex(targetBuild.Init),
		RuntimeSHA256: sha256Hex(targetBuild.Runtime), Allowed: []string{"distributeFrom(address,address,uint256)"}, Senders: 1,
		ConstructorArgs: map[string]any{"token_": tokenAddress.Hex()}, Observer: observerSpec{Kind: "erc20_supply_conservation"},
		ERC20: &erc20Spec{Contract: "SeedBridgeERC20", SourcePath: tokenRel, SourceKey: "SeedBridgeERC20.sol",
			SourceSHA256: sha256Hex(tokenSource), Solc: "0.8.36", EVMVersion: "shanghai", InitSHA256: sha256Hex(tokenBuild.Init),
			RuntimeSHA256: sha256Hex(tokenBuild.Runtime), Address: tokenAddress.Hex(), TotalSupply: v2ERC20Supply, ApproveTarget: true},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "spec.json")
	raw, err := json.Marshal(spec)
	if err != nil || os.WriteFile(path, raw, 0o644) != nil {
		t.Fatalf("write ERC20 probe spec: %v", err)
	}
	fx, err := loadSpecFixture(path)
	if err != nil {
		t.Fatal(err)
	}
	return fx
}

func TestERC20SpecRejectsHelperCombinationWithDifferentDeploymentOrder(t *testing.T) {
	fx := loadERC20ProbeFixtureForTest(t)
	spec := *fx.Spec
	personalRaw, err := os.ReadFile(filepath.Join(fx.Root, "evidence", "targeted_v1", "cases", "personal_bank", "spec.json"))
	if err != nil {
		t.Fatal(err)
	}
	var personal targetSpec
	if err := json.Unmarshal(personalRaw, &personal); err != nil {
		t.Fatal(err)
	}
	spec.ID = "v2-erc20-helper-rejected"
	spec.Observer = personal.Observer
	spec.Helper = personal.Helper
	token := *spec.ERC20
	token.Address = crypto.CreateAddress(deployer, 2).Hex()
	spec.ERC20 = &token
	path := filepath.Join(t.TempDir(), "spec.json")
	raw, err := json.Marshal(spec)
	if err != nil || os.WriteFile(path, raw, 0o644) != nil {
		t.Fatalf("write combined spec: %v", err)
	}
	if _, err := loadSpecFixture(path); err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("loader accepted helper plus ERC20 or rejected for an unrelated reason: %v", err)
	}
}

func TestERC20ObserverKeepsPreviouslyNamedRecipientsTracked(t *testing.T) {
	fx := loadERC20ProbeFixtureForTest(t)
	data, err := fx.ABI.Pack("distributeFrom", deployer, other, big.NewInt(1))
	if err != nil {
		t.Fatal(err)
	}
	stored := crypto.CreateAddress(actor, 9)
	step := stepRecord{Calldata: "0x" + hex.EncodeToString(data)}
	ledger := map[string]string{"erc20:balance:" + stored.Hex(): "11"}
	addresses, err := erc20ObservedAddresses(fx, &step, ledger)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, address := range addresses {
		found = found || address == stored
	}
	if !found {
		t.Fatalf("previously named ERC20 recipient was dropped from tracking: %v", addresses)
	}
}

func TestERC20ProbeMedusaCompilationAndFoundryHalmosHarnessAgree(t *testing.T) {
	fx := loadERC20ProbeFixtureForTest(t)
	compilation, err := externalFuzzerCompilation(fx)
	if err != nil {
		t.Fatal(err)
	}
	artifact, ok := compilation.SourcePathToArtifact[fx.ERC20SourcePath]
	if !ok {
		t.Fatal("Medusa prebuilt compilation omits the generic ERC20 source")
	}
	contract, ok := artifact.Contracts[fx.ERC20Contract]
	if !ok || !bytes.Equal(contract.InitBytecode, fx.ERC20Init) || !bytes.Equal(contract.RuntimeBytecode, fx.ERC20Runtime) {
		t.Fatal("Medusa prebuilt compilation changed the generic ERC20 bytecode")
	}
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	template, err := os.ReadFile(filepath.Join(root, "adapters", "medusa", "support", "v2", "ERC20Harness.t.sol.tpl"))
	if err != nil {
		t.Fatal(err)
	}
	harness := strings.ReplaceAll(string(template), "{{TARGET_RUNTIME_HEX}}", hex.EncodeToString(fx.Runtime))
	harness = strings.ReplaceAll(harness, "{{ERC20_RUNTIME_HEX}}", hex.EncodeToString(fx.ERC20Runtime))
	harness = strings.ReplaceAll(harness, "{{TARGET_ADDRESS}}", targetAddress.Hex())
	harness = strings.ReplaceAll(harness, "{{ERC20_ADDRESS}}", fx.ERC20Address.Hex())
	if strings.Contains(harness, "{{") {
		t.Fatal("ERC20 harness has an unresolved template token")
	}
	dir := t.TempDir()
	foundry := fmt.Sprintf("[profile.default]\nsrc = \"test\"\ntest = \"test\"\nlibs = [%q]\nsolc = \"0.8.36\"\nevm_version = \"shanghai\"\n", filepath.Join(root, "evidence", "external-40", "pilot", "platypus", "lib"))
	if err := os.WriteFile(filepath.Join(dir, "foundry.toml"), []byte(foundry), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test", "ERC20Harness.t.sol"), []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("forge", "test", "--root", dir, "--match-test", "test_standard_semantics", "-q")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Foundry ERC20 harness failed: %v\n%s", err, output)
	}
	result := runProbeHalmos(t, "ERC20HarnessTest", "check_standard_semantics", harness)
	if result.ExitCode != 0 || probeModelCount(t, result) != 0 {
		t.Fatalf("Halmos ERC20 harness disagrees with Foundry: %+v", result)
	}
}

func TestERC20ProbeRunsThroughMedusaWithFrozenSetup(t *testing.T) {
	fx := loadERC20ProbeFixtureForTest(t)
	reports := make([]runReport, 0, 2)
	for _, enabled := range []bool{true, false} {
		dir := t.TempDir()
		opts := runOptions{Output: filepath.Join(dir, "warmup.json"), CorpusDir: filepath.Join(dir, "corpus"),
			Seed: 9301, Tests: 1, MaxSteps: 1, Timeout: 10 * time.Second, Observe: enabled, External: true}
		if err := os.MkdirAll(opts.CorpusDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := runObserved(fx, opts); err != nil {
			t.Fatal(err)
		}
		report := readReport(t, opts.Output)
		if report.Status != "complete" || report.CompletedSequences != 1 || report.Deployment["erc20"] != fx.ERC20Address.Hex() ||
			report.Deployment["erc20_total_supply"] != v2ERC20Supply {
			t.Fatalf("Medusa did not preserve the frozen ERC20 setup: %+v", report.Deployment)
		}
		if report.Build["erc20_source_sha256"] != sha256Hex(mustRead(fx.ERC20SourcePath)) ||
			report.Build["erc20_init_bytecode_sha256"] != sha256Hex(fx.ERC20Init) ||
			report.Build["erc20_runtime_bytecode_sha256"] != sha256Hex(fx.ERC20Runtime) {
			t.Fatalf("Medusa report omits the frozen ERC20 build hashes: %+v", report.Build)
		}
		reports = append(reports, report)
	}
	on, off := reports[0], reports[1]
	if on.CoverageDigest != off.CoverageDigest || len(on.Sequences) != 1 || len(off.Sequences) != 1 ||
		len(on.Sequences[0].Steps) != 1 || len(off.Sequences[0].Steps) != 1 {
		t.Fatalf("ERC20 observer on/off changed run structure: on=%+v off=%+v", on, off)
	}
	left, right := on.Sequences[0].Steps[0], off.Sequences[0].Steps[0]
	if left.Calldata != right.Calldata || left.Status != right.Status || left.GasUsed != right.GasUsed ||
		left.StateRootAfterObserver != right.StateRootAfterObserver || left.Goal == nil || left.PropertyHolds == nil ||
		right.Goal != nil || right.PropertyHolds != nil || right.Ledger != nil {
		t.Fatalf("ERC20 observer on/off changed execution or leaked a disabled verdict: on=%+v off=%+v", left, right)
	}
}
